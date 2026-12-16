package telegram

import (
	"context"
	"strings"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// SetAppURL sets the web app address that references in a reply link to. Call
// it before Register; without it references stay as the agent wrote them.
func (o *Outbound) SetAppURL(appURL string) { o.appURL = appURL }

// linkReplyReferences gives the Multica references in a final reply a web
// address: Telegram drops a mention:// link and shows only its label. Streamed
// frames are left alone, as the final edit replaces them.
//
// hidePreview is true when every web link in the result is one added here.
// Telegram previews a message's link, and a Multica page needs a sign-in, so
// its preview says nothing about the issue.
func (o *Outbound) linkReplyReferences(ctx context.Context, workspaceID, content string) (linked string, hidePreview bool) {
	id, err := util.ParseUUID(workspaceID)
	if err != nil {
		return content, false
	}
	linked = channel.LinkWorkspaceReferences(content, o.appURL, id, func() (db.Workspace, error) {
		return o.q.GetWorkspace(ctx, id)
	})
	return linked, linked != content && !strings.Contains(content, "http://") && !strings.Contains(content, "https://")
}
