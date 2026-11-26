package telegram

import (
	"context"
	"errors"
	"strings"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/util"
)

// SetAppURL sets the web app address that references in a reply link to. Call
// it before Register; without it references stay as the agent wrote them.
func (o *Outbound) SetAppURL(appURL string) { o.appURL = appURL }

// replyPart is one message of a final reply.
type replyPart struct {
	// text is the Markdown sent as HTML, with references linked.
	text string
	// plain is the part as the agent wrote it, sent when Telegram refuses the
	// HTML. Its links would be raw addresses counted against the length cap.
	plain string
	// preview is the link preview for the HTML send, nil for Telegram's
	// default.
	preview *linkPreviewOptions
}

// replyParts splits a final reply into messages and gives the Multica
// references in each a web address: Telegram drops a mention:// link and
// shows only its label. Streamed frames are left alone, as the final edit
// replaces them.
//
// The split is made on the text as written, so a delivery resumed in another
// process gets the same parts whether or not the workspace read succeeds, and
// a longer address can never move a boundary into a link. References are
// found on the whole text, so code fences and reference definitions that span
// a boundary are still read correctly; a reference cut by a boundary stays as
// written.
func (o *Outbound) replyParts(ctx context.Context, workspaceID, content string) []replyPart {
	spans := chunkSpans(content, maxMessageUnits)
	var links []channel.ReferenceLink
	var urls []channel.WebURL
	if id, err := util.ParseUUID(workspaceID); err == nil {
		links = channel.WorkspaceReferenceLinks(content, o.appURL, func() (channel.WorkspaceLinkInfo, error) {
			ws, err := o.q.GetWorkspace(ctx, id)
			if err != nil {
				return channel.WorkspaceLinkInfo{}, err
			}
			if ws.ID != id {
				return channel.WorkspaceLinkInfo{}, errors.New("telegram: workspace read returned another workspace")
			}
			return channel.WorkspaceLinkInfo{Slug: ws.Slug, IssuePrefix: ws.IssuePrefix}, nil
		})
	}
	if len(links) > 0 {
		urls = channel.WebURLs(content)
	}
	parts := make([]replyPart, len(spans))
	for i, span := range spans {
		plain := content[span.start:span.end]
		parts[i] = replyPart{
			text:    span.reopen + channel.ApplyReferenceLinks(plain, span.start, links),
			plain:   span.reopen + plain,
			preview: partPreview(span, links, urls),
		}
	}
	return parts
}

// partPreview keeps Telegram's link preview on the agent's own links. A
// Multica page needs a sign-in, so its preview says nothing about the issue:
// a part whose only web links were added here shows none, and a part that
// also has one of the agent's links names that link, because Telegram
// otherwise previews whichever comes first.
func partPreview(span textSpan, links []channel.ReferenceLink, urls []channel.WebURL) *linkPreviewOptions {
	added := false
	for _, link := range links {
		if link.URL != "" && link.Within(span.start, span.end) {
			added = true
			break
		}
	}
	if !added {
		return nil
	}
	for _, u := range urls {
		// Only a link wholly in this part is named; half of one cut by a
		// boundary is not an address Telegram can preview.
		if u.Start >= span.start && u.End <= span.end {
			target := u.URL
			if !strings.Contains(target, "://") {
				target = "http://" + target
			}
			return &linkPreviewOptions{URL: target}
		}
	}
	return &linkPreviewOptions{IsDisabled: true}
}
