package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// maxFirstTurnIssueBytes bounds the issue record a claim carries. The record
// lands in the per-turn prompt, which some runtimes receive on the command
// line, and Windows caps a whole command line at 32K characters. A larger
// record (a long description, a large source context) is left to the agent's
// own read, as before.
const maxFirstTurnIssueBytes = 16 << 10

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

// firstTurnIssue renders the claim's FirstTurnIssue (MUL-11514): the record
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
// It also returns the issue the record was rendered from, which can carry a
// newer description than the row the claim loaded, so that the claim's issue
// snapshot describes what this run was handed.
//
// It returns a nil record whenever any part of that cannot be established — a
// failed read, a comment on the issue, an issue the run may not see, a record
// over maxFirstTurnIssueBytes — and the agent then reads the issue itself.
func (h *Handler) firstTurnIssue(r *http.Request, task *db.AgentTaskQueue, issue db.Issue) (json.RawMessage, db.Issue) {
	ctx := r.Context()
	comments, err := h.Queries.ListCommentsForIssue(ctx, db.ListCommentsForIssueParams{
		IssueID:     issue.ID,
		WorkspaceID: issue.WorkspaceID,
		Limit:       1,
	})
	if err != nil || len(comments) > 0 {
		return nil, issue
	}
	hidden, err := h.hiddenProjectsForAgentRun(ctx, issue.WorkspaceID, uuidToString(task.AgentID), uuidToString(task.ID))
	if err != nil || !hidden.CanSeeProject(issue.ProjectID) {
		return nil, issue
	}
	issue = h.flushIssueDescriptionForAgent(ctx, issue)

	// The claim request is the daemon's, not the agent's. The detail's
	// blocker projection resolves the reader's hidden projects from its
	// blocker viewer's requestReads, so seed those with the run's and make
	// that the viewer.
	reads := &requestReads{}
	reads.hidden().set(issue.WorkspaceID, hidden)
	agentRead := r.WithContext(context.WithValue(ctx, requestReadsKey{}, reads))
	agentRead = agentRead.WithContext(context.WithValue(agentRead.Context(), blockerViewerKey{}, agentRead))

	detail, err := h.issueDetailResponse(agentRead, issue, hidden, allIssueDetailReadNeeds(), attachmentURLModeStable)
	if err != nil {
		return nil, issue
	}
	encoded, err := json.Marshal(projectIssueDetailPayload(detail, nil, true))
	if err != nil {
		return nil, issue
	}
	if len(encoded) > maxFirstTurnIssueBytes {
		slog.Debug("claim: first-turn issue over budget; agent reads it",
			"task_id", uuidToString(task.ID), "issue_id", uuidToString(issue.ID), "bytes", len(encoded))
		return nil, issue
	}
	return encoded, issue
}
