package lark

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type referenceLinkQueries interface {
	GetWorkspace(context.Context, pgtype.UUID) (db.Workspace, error)
}

// linkReplyReferences formats the outbound copy using workspace metadata.
func (p *Patcher) linkReplyReferences(ctx context.Context, workspaceID pgtype.UUID, content string) string {
	return channel.LinkWorkspaceReferences(content, p.cfg.AppURL, workspaceID, func() (db.Workspace, error) {
		return p.queries.GetWorkspace(ctx, workspaceID)
	})
}
