package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The queue door for Triage (MUL-7189 §2.3).
//
// The rule is narrower than "an issue in Triage runs nothing": Triage has no
// EXECUTOR. Nothing may derive one from the issue — the assignee, a prefilled
// owner, a squad leader, an automatic retry — because that is precisely what
// the triager is still deciding. Prefilling an owner is how a run starts today,
// and the triager must record its reasoning as a comment, so without this the
// triager would dispatch the very owner it was only proposing.
//
// A person naming an agent by hand is a different act. It is a conversation
// with that agent, its cost is one the person chose, and no triager action
// produces it, so it keeps working — the same shape as backlog, which parks
// assignment but lets comments through, one notch tighter because in Triage the
// assignee is only a proposal.
//
// The check cannot live at the call sites: several paths enqueue without
// looking at status at all, and dispatchIssueRun discards the enqueue error
// entirely, so a missed call site would fail silently. It sits at the last
// point every issue-linked task passes through — immediately before the INSERT
// — and the upstream short-circuits exist only to make previews and dispatch
// reasons correct.
//
// Exactly two enqueue paths are exempt, and both are Triage's own:
//
//   - the Triage run itself, the one run an issue in Triage is allowed;
//   - accept, which moves the issue out of Triage in the same transaction that
//     enqueues the execution run, so it passes this check anyway.
//
// Both belong to sub-issues that are not built yet.

// RunOrigin tells the queue door where a run came from, which decides how
// Triage and unfinished blockers treat it.
//
// OriginDerived is the zero value on purpose: a caller that says nothing gets
// the strict answer, so a new enqueue path cannot leak past Triage or blockers
// by omission.
type RunOrigin int

const (
	// OriginDerived: the executor was worked out from the issue — its assignee
	// on assign or status change, its squad's leader, the parent of a finished
	// sub-issue, a retry of any of those. Refused in Triage and while the issue
	// has unfinished blockers.
	OriginDerived RunOrigin = iota
	// OriginNamed: a person or agent named this agent — an @mention, a reply
	// to something it said, or a conversation continuation. Allowed in Triage
	// and while the issue has unfinished blockers.
	OriginNamed
	// OriginCommentAssignee: a comment routed to the issue's assignee or
	// assigned squad leader without an explicit mention. Refused in Triage
	// (where the assignee is only a proposal), but allowed while the issue has
	// unfinished blockers because blockers hold assignment-driven starts rather
	// than comments.
	OriginCommentAssignee
)

// ErrIssueHasBlockers refuses derived runs until all prerequisites end.
var ErrIssueHasBlockers = errors.New("the issue is waiting for unfinished blockers")

// ErrIssueInTriage is returned by a derived enqueue path when the issue is
// waiting in Triage. Handlers render it as 403 issue_in_triage; background
// callers log it and drop the trigger.
var ErrIssueInTriage = errors.New("the issue is in triage, so nothing derived from it runs")

// ErrRerunSourceIsTriage is returned when a manual rerun names a triage run as
// the task to repeat. Handlers render it as 400: the request is well-formed and
// the issue may well be runnable — it is the target that is not an execution
// run. Redoing triage is re-triage.
var ErrRerunSourceIsTriage = errors.New("the source task is a triage run, which is redone by re-triaging the issue rather than by rerunning it")

// guardIssueNotInTriage refuses a DERIVED enqueue for an issue in Triage. q is
// the caller's own query handle so a transaction-scoped enqueue reads the
// status its own transaction wrote — the deferred-channel path creates the
// issue and its task together, and an uncommitted Triage issue must still be
// seen.
//
// A named run skips the read entirely: Triage never refuses it, so there is
// nothing to look up.
//
// A missing issue is not in Triage: the enqueue proceeds and fails (or not) on
// its own terms. A read error refuses, because a run that cannot be shown to be
// allowed must not start.
func guardIssueNotInTriage(ctx context.Context, q *db.Queries, issueID pgtype.UUID, origin RunOrigin) error {
	if origin == OriginNamed || !issueID.Valid {
		return nil
	}
	admission, err := q.GetIssueRunAdmission(ctx, issueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("issue admission: %w", err)
	}
	if admission.TriageState.Valid {
		return ErrIssueInTriage
	}
	if admission.Blocked && origin != OriginCommentAssignee {
		return ErrIssueHasBlockers
	}

	return nil
}

// guardAutoRetry is the queue door for an automatic retry of parent. Blockers
// hold assignment-driven starts rather than comments, so a run that answers a
// comment is retried past them just as it was admitted past them. Triage
// refuses every automatic retry, including one of a named run.
func guardAutoRetry(ctx context.Context, q *db.Queries, parent db.AgentTaskQueue) error {
	origin := OriginDerived
	if parent.TriggerCommentID.Valid {
		origin = OriginCommentAssignee
	}
	if err := guardIssueNotInTriage(ctx, q, parent.IssueID, origin); err != nil {
		return err
	}
	if !parent.IssueID.Valid || !parent.AgentID.Valid {
		return nil
	}
	agent, err := q.GetAgent(ctx, parent.AgentID)
	if err != nil || agent.ShareRuntime {
		return nil
	}
	subject := TaskContextExecutionMember(parent)
	if !subject.Valid {
		subject = TaskContextRuntimeOverride(parent)
	}
	if !subject.Valid && parent.RuntimeID.Valid {
		if rt, rerr := q.GetAgentRuntime(ctx, parent.RuntimeID); rerr == nil && rt.OwnerID.Valid {
			subject = rt.OwnerID
		}
	}
	if !subject.Valid {
		subject = parent.OriginatorUserID
	}
	if !subject.Valid {
		return nil
	}
	issue, ierr := q.GetIssue(ctx, parent.IssueID)
	if ierr != nil {
		return nil
	}
	return ValidateIssueSmartRuntimeOwner(ctx, q, issue, subject)
}

// TriageContextType marks a task as a Triage run in its context JSONB
// (MUL-7189 §3.6). Triage runs carry no retry budget and no resumable session:
// a fresh triage of the current entry is always the right recovery, and a later
// execution run on the accepted issue must not inherit the triage conversation.
const TriageContextType = "triage"

// IsTriageTask reports whether a task is a Triage run. The marker lives in the
// task's context rather than a column, so a task written before Triage existed
// reads as false.
//
// Exported because the daemon claim handler needs the same answer: it resolves
// a manual rerun's session from the named source task, which no query-level
// exclusion can reach.
func IsTriageTask(t db.AgentTaskQueue) bool {
	if len(t.Context) == 0 {
		return false
	}
	var payload struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(t.Context, &payload) == nil && payload.Type == TriageContextType
}
