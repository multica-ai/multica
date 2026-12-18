package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// maxFirstTurnIssueBytes bounds the issue record a claim carries. The record
// lands in the per-turn prompt, which some runtimes receive on the command
// line, and Windows caps a whole command line at 32K characters. A larger
// record (a long description, a large source context) is left to the agent's
// own read, as before.
const maxFirstTurnIssueBytes = 16 << 10

// firstTurnIssueBudget caps total time spent assembling optional
// first_turn_issue records across an entire claim request (single or batch).
// Leaving headroom below the request deadline guarantees that a slow collab
// flush or optional read never starves remaining tasks or claim finalization.
var (
	firstTurnIssueBudget          = 250 * time.Millisecond
	firstTurnIssueRequestHeadroom = 500 * time.Millisecond
)

type firstTurnBudgetKey struct{}

type firstTurnBudget struct {
	once     sync.Once
	duration time.Duration
	deadline time.Time
}

func (b *firstTurnBudget) resolve(parent context.Context) (time.Time, bool) {
	b.once.Do(func() {
		b.deadline = time.Now().Add(b.duration)
	})
	deadline := b.deadline
	if reqDeadline, ok := parent.Deadline(); ok {
		capped := reqDeadline.Add(-firstTurnIssueRequestHeadroom)
		if capped.Before(deadline) {
			deadline = capped
		}
	}
	return deadline, deadline.After(time.Now())
}

// withFirstTurnIssueBudget attaches a shared optional-read budget to a claim
// request so all tasks in a batch share one bounded window starting at the
// first eligible first-turn attempt, while always preserving headroom below
// the request deadline.
func withFirstTurnIssueBudget(r *http.Request) *http.Request {
	budget := &firstTurnBudget{duration: firstTurnIssueBudget}
	return r.WithContext(context.WithValue(r.Context(), firstTurnBudgetKey{}, budget))
}

func firstTurnIssueContext(parent context.Context) (context.Context, context.CancelFunc, bool) {
	if parent.Err() != nil {
		return nil, nil, false
	}
	budget, ok := parent.Value(firstTurnBudgetKey{}).(*firstTurnBudget)
	if !ok || budget == nil {
		budget = &firstTurnBudget{duration: firstTurnIssueBudget}
	}
	deadline, valid := budget.resolve(parent)
	if !valid {
		return nil, nil, false
	}
	ctx, cancel := context.WithDeadline(parent, deadline)
	return ctx, cancel, true
}

// claimNeedsFirstTurnIssue reports whether this claim starts an agent cold on
// an issue with nothing but the assignment to go on: the run whose prompt opens
// with the issue read and the comment scan. Every other issue run has its own
// opening — a triggering comment, a wakeup, an autopilot run, a doc
// discussion, a resumed session with its deltas — and keeps it.
func claimNeedsFirstTurnIssue(r *http.Request, task *db.AgentTaskQueue, resp *AgentTaskResponse) bool {
	return requestHasClientCapability(r, protocol.DaemonCapabilityFirstTurnIssueV1) &&
		task.IssueID.Valid &&
		!task.TriggerCommentID.Valid && len(task.CoalescedCommentIds) == 0 &&
		!task.ChatSessionID.Valid && !task.AutopilotRunID.Valid && !task.DocID.Valid &&
		resp.WakeupID == "" && resp.PriorSessionID == "" &&
		resp.PriorWorkDir == "" && !resp.PriorSessionResumeUnavailable
}

// firstTurnIssue renders the claim's FirstTurnIssue (MUL-11508): the record
// `multica issue get <id> --compact --output json` would print for this run's
// agent, sent only when the issue has no comments, so that together they
// answer workflow steps 1 and 2 before the agent starts.
//
// The record goes through GetIssue's own rendering, with what that read would
// apply for the agent: the run's project visibility (the originator's and the
// agent owner's, projectaccess.RunPrincipals), the description people are
// still typing, and stable attachment URLs, which the CLI asks for. Pinned
// comments need no read: an issue without comments has none, and the compact
// record omits an empty list.
//
// When live collaborative editing is enabled, flush runs fail-closed under the
// request's shared optional budget, and both run-principal project visibility
// and comment emptiness are re-verified against the reloaded issue row so a
// concurrent project move, permission change, or new comment during the flush
// can never leak restricted content or skip comment catch-up.
//
// It also returns the issue the record was rendered from, which can carry a
// newer description than the row the claim loaded, so that the claim's issue
// snapshot describes what this run was handed.
//
// It returns a nil record whenever any part of that cannot be established —
// budget exhausted, flush error, failed read, a comment on the issue, an issue
// the run may not see, or a record over maxFirstTurnIssueBytes — and the agent
// then reads the issue itself.
func (h *Handler) firstTurnIssue(r *http.Request, task *db.AgentTaskQueue, origIssue db.Issue) (json.RawMessage, db.Issue) {
	budgetCtx, cancel, ok := firstTurnIssueContext(r.Context())
	if !ok {
		return nil, origIssue
	}
	defer cancel()

	comments, err := h.Queries.ListCommentsForIssue(budgetCtx, db.ListCommentsForIssueParams{
		IssueID:     origIssue.ID,
		WorkspaceID: origIssue.WorkspaceID,
		Limit:       1,
	})
	if err != nil || len(comments) > 0 {
		return nil, origIssue
	}
	hidden, err := h.hiddenProjectsForAgentRun(budgetCtx, origIssue.WorkspaceID, uuidToString(task.AgentID), uuidToString(task.ID))
	if err != nil || !hidden.CanSeeProject(origIssue.ProjectID) {
		return nil, origIssue
	}

	hadCollab := h.issueCollab(budgetCtx) != nil
	issue, flushOK := h.flushIssueDescriptionForFirstTurn(budgetCtx, origIssue)
	if !flushOK {
		return nil, origIssue
	}
	if hadCollab {
		// Re-verify access and comment emptiness against the reloaded row after
		// the network flush so concurrent moves to restricted projects, access
		// revocations, or new comments fail closed.
		hidden, err = h.hiddenProjectsForAgentRun(budgetCtx, issue.WorkspaceID, uuidToString(task.AgentID), uuidToString(task.ID))
		if err != nil || !hidden.CanSeeProject(issue.ProjectID) {
			return nil, origIssue
		}
		comments, err = h.Queries.ListCommentsForIssue(budgetCtx, db.ListCommentsForIssueParams{
			IssueID:     issue.ID,
			WorkspaceID: issue.WorkspaceID,
			Limit:       1,
		})
		if err != nil || len(comments) > 0 {
			return nil, origIssue
		}
	}

	// The claim request is the daemon's, not the agent's. The detail's
	// blocker projection resolves the reader's hidden projects from its
	// blocker viewer's requestReads, so seed those with the run's and make
	// that the viewer.
	reads := &requestReads{}
	reads.hidden().set(issue.WorkspaceID, hidden)
	agentRead := r.WithContext(context.WithValue(budgetCtx, requestReadsKey{}, reads))
	agentRead = agentRead.WithContext(context.WithValue(agentRead.Context(), blockerViewerKey{}, agentRead))

	detail, err := h.issueDetailResponse(agentRead, issue, hidden, allIssueDetailReadNeeds(), attachmentURLModeStable)
	if err != nil || budgetCtx.Err() != nil {
		return nil, origIssue
	}
	encoded, err := json.Marshal(projectIssueDetailPayload(detail, nil, true))
	if err != nil {
		return nil, origIssue
	}
	if len(encoded) > maxFirstTurnIssueBytes {
		slog.Debug("claim: first-turn issue over budget; agent reads it",
			"task_id", uuidToString(task.ID), "issue_id", uuidToString(issue.ID), "bytes", len(encoded))
		return nil, origIssue
	}
	return encoded, issue
}
