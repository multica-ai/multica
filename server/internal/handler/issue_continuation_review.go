package handler

import (
	"context"
	"log/slog"

	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// armContinuationReview wires the reviewer/assignee watcher pair for one issue
// after a write committed. It is best-effort by design: the pair is derived
// state, and failing to arm it must not fail the request that moved the assignee.
// The next create or assign write re-arms the card; no sweep does it in the
// background, because a watcher that arrives after the run already ended is the
// failure this change exists to remove.
func (h *Handler) armContinuationReview(ctx context.Context, issue db.Issue) {
	if _, err := (&service.IssueWakeupService{Tasks: h.TaskService}).ArmContinuationReview(ctx, issue); err != nil {
		slog.Warn("continuation review arm failed", "issue_id", uuidToString(issue.ID), "error", err)
	}
}
