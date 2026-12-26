package lark

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type referenceLinkQueries interface {
	GetWorkspace(context.Context, pgtype.UUID) (db.Workspace, error)
}

// linkReplyReferences formats the outbound copy using workspace metadata.
func (p *Patcher) linkReplyReferences(ctx context.Context, workspaceID pgtype.UUID, content string) string {
	if !workspaceID.Valid {
		return content
	}
	return channel.LinkWorkspaceReferences(content, p.cfg.AppURL, func() (channel.WorkspaceLinkInfo, error) {
		ws, err := p.queries.GetWorkspace(ctx, workspaceID)
		if err != nil {
			return channel.WorkspaceLinkInfo{}, err
		}
		if ws.ID != workspaceID {
			return channel.WorkspaceLinkInfo{}, errors.New("lark: workspace read returned another workspace")
		}
		return channel.WorkspaceLinkInfo{Slug: ws.Slug, IssuePrefix: ws.IssuePrefix}, nil
	})
}
