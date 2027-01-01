package handler

import (
	"context"
	"fmt"

	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// armContinuationReviewForWrite wires the reviewer/assignee watcher pair inside the
// issue write's own transaction, and only when that write moved the assignee.
//
// Committing the pair with the card is what makes a half that cannot be armed fail the
// write instead of leaving a card that looks watched: the request answers with an error,
// the card stays where it was, and no forward-only pair is left dispatching a reviewer
// who has no route back to the assignee. A card whose arming was refused is re-armed by
// the caller's retry through the same endpoint — no background pass does it.
func (h *Handler) armContinuationReviewForWrite(ctx context.Context, q *db.Queries, prev, issue db.Issue) error {
	if h.TaskService == nil {
		return nil
	}
	if prev.AssigneeType.String == issue.AssigneeType.String && uuidToString(prev.AssigneeID) == uuidToString(issue.AssigneeID) {
		return nil
	}
	if _, err := (&service.IssueWakeupService{Tasks: h.TaskService}).ArmContinuationReview(ctx, q, service.ContinuationReviewArmInput{
		Issue:          issue,
		PrevAssigneeID: prev.AssigneeID,
	}); err != nil {
		return fmt.Errorf("%w: %w", service.ErrContinuationReviewArm, err)
	}
	return nil
}
