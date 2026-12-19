package handler

import (
	"context"
	"log/slog"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// DispatchSynthesizedCommentTriggers runs the comment trigger pipeline for a
// comment TaskService synthesized itself (the completion fallback), which no
// request carried and which therefore never reached this pipeline. Without it,
// an @mention in an agent's final output is written but nobody is woken, while
// the same text posted through the comment API or reported by the daemon does
// dispatch.
//
// It is a thin wrapper over triggerTasksForCommentMode on purpose: explicit
// @agent / @squad mention resolution, the invocation gate, enqueue/coalesce,
// direct squad handoff, blocked runtime notices and dedup stay in the one place
// that already implements them. The mode only skips implicit routes (issue
// assignee, assigned or guest squad-leader fallback, thread parent,
// conversation continuation) when the output names no explicit agent or squad,
// so a silent completion wakes nobody. When the output does carry an explicit
// mention, routing is the normal explicit-comment behavior, including the
// all-refused fallback that routes the comment as if those mentions were absent.
// That fallback consults the parent comment through routeGuestSquadLeaderFallback
// (the guest squad-leader reply route, whose trigger source is thread_parent);
// there is no generic thread-parent fallback for an agent-authored comment, and
// the parent is loaded below only for that guest route. Notes (`/note`) still
// dispatch nothing.
// Only "comment" rows reach this path: a "system" row is a failure or repair
// notice whose text can contain '@' without meaning a mention.
//
// The comment's source_task_id is the completed task, so the pipeline reads it
// as the authoring run and excludes that run from its own cascade.
//
// Self-suppression is the pipeline's job and is deliberately NOT duplicated
// here. A mention of the author itself is dropped by the pipeline's A2A guard,
// which compares the mention against the comment's source_task_id
// (opts.AuthoringTaskID); a squad leader re-waking itself is dropped by
// shouldSuppressSquadLeaderSelfTrigger, which on purpose still lets a
// same-squad worker's result wake its leader. Suppressing "the comment's
// author" here would instead kill that legitimate worker→leader path, and it
// would diverge from the HTTP and daemon comment paths — which pass no author
// filter, and for which no suppressed_agent_ids list is persisted on the
// synthesized row. There is one suppression rule, and it lives in the pipeline.
//
// Known limitation: a synthesized comment has no server-side bound on the
// trigger chain it starts — A's final output may @B, B's final output may @A,
// and so on. The explicit-comment path has exactly the same property (upstream
// relies on prompt guidance to stop it), and this function intentionally does
// not invent a second, weaker rule for the synthesized path alone. A real
// bound needs a durable marker carried across both paths (trigger_evidence_kind
// plumbed through, or a new column) plus the same coverage for explicit
// comments; adding it here only would make the two paths disagree.
func (h *Handler) DispatchSynthesizedCommentTriggers(ctx context.Context, issue db.Issue, comment db.Comment) {
	var parentComment *db.Comment
	if comment.ParentID.Valid {
		// The all-refused fallback passes this parent to
		// routeGuestSquadLeaderFallback, which recognizes a worker reply to a
		// guest squad leader's delegation from that delegation comment. Resolve
		// it the way the reconcile path does; a missing parent leaves the
		// fallback without a guest route rather than aborting the dispatch.
		parent, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID:          comment.ParentID,
			WorkspaceID: issue.WorkspaceID,
		})
		if err != nil {
			slog.Warn("synthesized comment trigger: load parent comment failed",
				"issue_id", uuidToString(issue.ID),
				"comment_id", uuidToString(comment.ID),
				"parent_id", uuidToString(comment.ParentID),
				"error", err)
		} else {
			parentComment = &parent
		}
	}
	// An agent-authored comment is authorized by the human at the top of its
	// trigger chain, not by the agent principal (MUL-3963). Resolved exactly as
	// the daemon comment path does; a chain with no human stays empty rather
	// than borrowing the author as a stand-in originator.
	originatorUserID := uuidToString(h.TaskService.ResolveOriginatorFromTriggerComment(ctx, issue.WorkspaceID, comment.ID))
	outcomes, noAgentRoute, fallbackEnqueued := h.triggerTasksForCommentMode(ctx, issue, comment, parentComment, "agent", uuidToString(comment.AuthorID), originatorUserID, nil, commentSteerRequest{}, true)
	if isNoteComment(comment.Content) {
		return
	}
	// No caller sees a receipt for a synthesized comment, so the pipeline's
	// outcomes are reported here instead. A refusal that is an infrastructure or
	// authorization failure is an error: it means the mention was not dispatched
	// for a reason nobody will be told about. Every other outcome — including a
	// deliberate refusal such as self_trigger_suppressed or target_unavailable —
	// is a real answer and folds into the one summary line, which also records
	// whether the comment had no agent route at all. Any run handled by the
	// all-refused fallback is added to enqueued and reported separately as
	// fallback_enqueued, since it has no explicit-mention outcome of its own.
	enqueued, blocked := fallbackEnqueued, 0
	for _, outcome := range outcomes {
		switch outcome.Status {
		case DispatchQueued, DispatchCoalesced, DispatchSteered:
			enqueued++
		case DispatchBlocked:
			blocked++
			if synthesizedCommentDispatchFailure(outcome.ReasonCode) {
				slog.Error("synthesized comment trigger blocked by infrastructure or permission failure",
					"issue_id", uuidToString(issue.ID),
					"comment_id", uuidToString(comment.ID),
					"target_type", outcome.TargetType,
					"target_id", outcome.TargetID,
					"reason", outcome.ReasonCode)
			}
		}
	}
	slog.Info("synthesized comment dispatched agent triggers",
		"issue_id", uuidToString(issue.ID),
		"comment_id", uuidToString(comment.ID),
		"author_agent_id", uuidToString(comment.AuthorID),
		"targets", len(outcomes),
		"enqueued", enqueued,
		"fallback_enqueued", fallbackEnqueued,
		"blocked", blocked,
		"no_agent_route", noAgentRoute)
}

// synthesizedCommentDispatchFailure reports whether a blocked target's reason is
// an infrastructure or authorization failure — the dispatch did not happen for a
// reason no caller of a synthesized comment can see — rather than a per-target
// refusal the explicit-comment path already reports to whoever posted it.
func synthesizedCommentDispatchFailure(reason DispatchReasonCode) bool {
	switch reason {
	case ReasonInternalError, ReasonAttributionBlocked, ReasonProjectAccessBlocked:
		return true
	}
	return false
}
