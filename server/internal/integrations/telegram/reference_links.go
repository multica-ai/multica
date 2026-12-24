package telegram

import (
	"context"
	"errors"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/util"
)

// SetAppURL sets the web app address that references in a reply link to. Call
// it before Register; without it references stay as the agent wrote them.
func (o *Outbound) SetAppURL(appURL string) { o.appURL = appURL }

// replyPart is one message of a final reply.
type replyPart struct {
	// text is the Markdown sent as a rich message, with references linked.
	text string
	// plain is the part as the agent wrote it, sent when Telegram refuses the
	// rich message. Its links would be raw addresses counted against the length
	// cap.
	plain string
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
	parts := make([]replyPart, len(spans))
	for i, span := range spans {
		plain := content[span.start:span.end]
		parts[i] = replyPart{
			text:  span.reopen + channel.ApplyReferenceLinks(plain, span.start, links),
			plain: span.reopen + plain,
		}
	}
	return parts
}
