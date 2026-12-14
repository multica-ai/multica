package handler

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// reconcileUnclaimedRuns brings the runs an agent assignee holds on an issue
// but no daemon has claimed yet in line with a status or assignee change,
// before the write's own run is decided. Runs answering a comment, wakeups, and claimed or running
// work are never touched: a reassignment still does not interrupt work in
// flight (MUL-4113).
//
//   - The issue went to someone else: the previous owner's runs were queued
//     for work it no longer has, so they are cancelled (MUL-10519). A workflow
//     handoff leaves that to the handoff's own stop_previous_assignee_runs
//     choice.
//   - The issue left in_review, and no handoff sent it back to the same owner:
//     the review the run was queued for is no longer wanted (MUL-10519).
//   - Otherwise the owner keeps the work, and its runs move to the step the
//     issue is on now, so a run started later can act on it instead of being
//     refused as working a step the issue left. A handoff into the owner's own
//     step is then covered by that run (MUL-10597).
func (h *Handler) reconcileUnclaimedRuns(ctx context.Context, prev, issue db.Issue, handoff bool, actorType, actorID string) {
	if h.TaskService == nil {
		return
	}
	// A squad keeps one run per stage it was handed, never rewritten once
	// queued, so only an agent's own runs follow the issue.
	if prev.AssigneeType.String != "agent" || !prev.AssigneeID.Valid {
		return
	}
	prevAgent := prev.AssigneeID
	sameOwner := issue.AssigneeType.String == "agent" && issue.AssigneeID == prevAgent
	switch {
	case !sameOwner:
		if !handoff {
			h.cancelUnclaimedRuns(ctx, issue, prevAgent, actorType, actorID, "reassigned")
		}
	case prev.Status == issue.Status:
	case !handoff && leftInReview(ctx, h.Queries, prev, issue):
		h.cancelUnclaimedRuns(ctx, issue, prevAgent, actorType, actorID, "left_in_review")
	default:
		moved, err := h.TaskService.RebindUnclaimedAssignmentTasks(ctx, issue.ID, prevAgent, issue.Status)
		if err != nil {
			slog.Warn("rebind unclaimed runs failed",
				"issue_id", uuidToString(issue.ID), "agent_id", uuidToString(prevAgent), "error", err)
		} else if moved > 0 {
			slog.Info("moved unclaimed runs to the issue's step",
				"issue_id", uuidToString(issue.ID), "agent_id", uuidToString(prevAgent),
				"count", moved, "prev_status", prev.Status, "status", issue.Status)
		}
	}
}

func (h *Handler) cancelUnclaimedRuns(ctx context.Context, issue db.Issue, agentID pgtype.UUID, actorType, actorID, reason string) {
	actor := service.TaskCancellationActor{Type: actorType}
	if id, err := parseUUIDString(actorID); err == nil {
		actor.ID = id
		actor.Name = h.actorDisplayName(ctx, issue.WorkspaceID, actorType, id)
	}
	cancelled, err := h.TaskService.CancelUnclaimedAssignmentTasks(ctx, issue.ID, agentID, actor)
	if err != nil {
		slog.Warn("cancel unclaimed runs failed",
			"issue_id", uuidToString(issue.ID), "agent_id", uuidToString(agentID), "error", err)
		return
	}
	if len(cancelled) > 0 {
		slog.Info("cancelled unclaimed runs",
			"issue_id", uuidToString(issue.ID), "agent_id", uuidToString(agentID),
			"count", len(cancelled), "reason", reason)
	}
}

// leftInReview reports whether a write moved the issue out of in_review,
// resolving custom statuses to the built-in behavior they inherit.
func leftInReview(ctx context.Context, q issuestatus.Querier, prev, issue db.Issue) bool {
	return issuestatus.Effective(ctx, q, prev.WorkspaceID, prev.Status) == "in_review" &&
		issuestatus.Effective(ctx, q, issue.WorkspaceID, issue.Status) != "in_review"
}
