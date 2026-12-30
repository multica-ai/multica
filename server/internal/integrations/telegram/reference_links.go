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
	// html is the rich message, with references linked. It is empty when it
	// would be longer than Telegram reads, and the part goes out as plain.
	html string
	// plain is the part as the agent wrote it, sent when Telegram refuses the
	// rich message. Its links would be raw addresses counted against the length
	// cap.
	plain string
}

// splitReply splits a reply into messages, with links applied. The split is
// made on the text as written, so a longer address can never move a boundary
// into a link; a reference cut by a boundary stays as written.
func splitReply(content string, links []channel.ReferenceLink) []replyPart {
	spans := chunkSpans(content, maxMessageUnits)
	parts := make([]replyPart, len(spans))
	for i, span := range spans {
		head, text := content[span.head.start:span.head.end], content[span.start:span.end]
		parts[i] = replyPart{
			html: formatHTML(channel.ApplyReferenceLinks(head, span.head.start, links) +
				span.row + channel.ApplyReferenceLinks(text, span.start, links)),
			plain: head + text,
		}
		if len(parts[i].html) > maxRichBytes {
			parts[i].html = ""
		}
	}
	return parts
}

// replyParts splits a final reply into messages and gives the Multica
// references in each a web address: Telegram drops a mention:// link and
// shows only its label. Streamed frames are left alone, as the final edit
// replaces them.
//
// A delivery resumed in another process gets the same parts whether or not the
// workspace read succeeds. References are found on the whole text, so code
// fences and reference definitions that span a boundary are still read
// correctly.
func (o *Outbound) replyParts(ctx context.Context, workspaceID, content string) []replyPart {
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
	return splitReply(content, links)
}
