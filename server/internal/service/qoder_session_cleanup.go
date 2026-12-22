package service

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A short grace period lets a cancelled run reach the bridge before the
// session is archived.
const qoderCleanupGrace = time.Minute

// EnqueueQoderSessionCleanup records one archive request per distinct session.
// It runs inside the caller's delete transaction: a failure rolls the delete
// back instead of silently losing the remote session mapping.
func EnqueueQoderSessionCleanup(ctx context.Context, qtx *db.Queries, workspaceID pgtype.UUID, reason string, sessionIDs []string) error {
	nextAttempt := pgtype.Timestamptz{Time: time.Now().Add(qoderCleanupGrace), Valid: true}
	for _, sessionID := range sessionIDs {
		if sessionID == "" {
			continue
		}
		if err := qtx.EnqueueQoderSessionCleanup(ctx, db.EnqueueQoderSessionCleanupParams{
			WorkspaceID:   workspaceID,
			SessionID:     sessionID,
			Action:        "archive",
			Reason:        reason,
			NextAttemptAt: nextAttempt,
		}); err != nil {
			return err
		}
	}
	return nil
}
