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
//   - A handoff into the owner's own step: the handoff's admission moves the
//     runs in the same transaction that decides whether one covers it
//     (createDirectWorkflowHandoffTask), and followHandoffStep moves any left
//     once the write's run is decided. Moving them here, before that
//     transaction, would let a daemon claim one already bound to the entered
//     step, and the handoff would queue a second run for the same step.
//   - Otherwise the owner keeps the work, and its runs move to the step the
//     issue is on now, so a run started later can act on it instead of being
//     refused as working a step the issue left (MUL-10597).
func (h *Handler) reconcileUnclaimedRuns(ctx context.Context, prev, issue db.Issue, handoff bool, actorType, actorID string) {
	if h.TaskService == nil {
		return
	}
	// A squad keeps workflow stage runs per stage it was handed, but when an
	// issue is reassigned away before its initial squad assignment run
	// (leader or direct first-executor) is claimed, cancel that unclaimed run
	// so the old squad cannot claim and run on an issue it no longer owns.
	if prev.AssigneeType.String == "squad" && prev.AssigneeID.Valid {
		sameSquad := issue.AssigneeType.String == "squad" && issue.AssigneeID == prev.AssigneeID
		if !sameSquad && !handoff {
			h.cancelUnclaimedSquadRuns(ctx, issue, prev.AssigneeID, actorType, actorID, "reassigned")
		}
		return
	}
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
	case prev.Status == issue.Status, handoff:
	case leftInReview(ctx, h.Queries, prev, issue):
		h.cancelUnclaimedRuns(ctx, issue, prevAgent, actorType, actorID, "left_in_review")
	default:
		h.rebindUnclaimedRuns(ctx, prev, issue)
	}
}

// followHandoffStep moves the owner's unclaimed runs to the step a handoff
// into its own step entered, once the write's run is decided. A handoff that
// queued or reused a run already moved them in its transaction; this covers a
// handoff that admitted none (suppressed, declined or refused). Nothing is
// admitted after it, so a daemon claiming a run meanwhile cannot double the
// step, and the move only applies while the issue still sits at that step, so
// a newer write that moved it on keeps its runs.
func (h *Handler) followHandoffStep(ctx context.Context, prev, issue db.Issue) {
	if h.TaskService == nil || prev.AssigneeType.String != "agent" || !prev.AssigneeID.Valid {
		return
	}
	if issue.AssigneeType.String != "agent" || issue.AssigneeID != prev.AssigneeID || prev.Status == issue.Status {
		return
	}
	h.rebindUnclaimedRuns(ctx, prev, issue)
}

func (h *Handler) rebindUnclaimedRuns(ctx context.Context, prev, issue db.Issue) {
	moved, err := h.TaskService.RebindUnclaimedAssignmentTasks(ctx, issue.ID, prev.AssigneeID, issue.Status)
	if err != nil {
		slog.Warn("rebind unclaimed runs failed",
			"issue_id", uuidToString(issue.ID), "agent_id", uuidToString(prev.AssigneeID), "error", err)
	} else if moved > 0 {
		slog.Info("moved unclaimed runs to the issue's step",
			"issue_id", uuidToString(issue.ID), "agent_id", uuidToString(prev.AssigneeID),
			"count", moved, "prev_status", prev.Status, "status", issue.Status)
	}
}

// afterUnclaimedRunsReconciledHook is nil in production; tests set it to
// inject a daemon claim between reconcileUnclaimedRuns and the write's own run
// decision.
var afterUnclaimedRunsReconciledHook func(ctx context.Context)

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

func (h *Handler) cancelUnclaimedSquadRuns(ctx context.Context, issue db.Issue, squadID pgtype.UUID, actorType, actorID, reason string) {
	actor := service.TaskCancellationActor{Type: actorType}
	if id, err := parseUUIDString(actorID); err == nil {
		actor.ID = id
		actor.Name = h.actorDisplayName(ctx, issue.WorkspaceID, actorType, id)
	}
	cancelled, err := h.TaskService.CancelUnclaimedSquadAssignmentTasks(ctx, issue.ID, squadID, actor)
	if err != nil {
		slog.Warn("cancel unclaimed squad runs failed",
			"issue_id", uuidToString(issue.ID), "squad_id", uuidToString(squadID), "error", err)
		return
	}
	if len(cancelled) > 0 {
		slog.Info("cancelled unclaimed squad runs",
			"issue_id", uuidToString(issue.ID), "squad_id", uuidToString(squadID),
			"count", len(cancelled), "reason", reason)
	}
}

// leftInReview reports whether a write moved the issue out of in_review,
// resolving custom statuses to the built-in behavior they inherit.
func leftInReview(ctx context.Context, q issuestatus.Querier, prev, issue db.Issue) bool {
	return issuestatus.Effective(ctx, q, prev.WorkspaceID, prev.Status) == "in_review" &&
		issuestatus.Effective(ctx, q, issue.WorkspaceID, issue.Status) != "in_review"
}
