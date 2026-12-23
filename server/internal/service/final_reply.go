package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

// Every completed issue run must leave at least one agent comment, so the user
// always sees something when a run ends. When the agent posted none, the
// platform posts the run's final output for it.
//
// The transaction that marks the run completed also reserves that comment in
// issue_pending_report. The comment itself follows after the commit, so failing
// to write it never keeps a run from completing. Until it is there, the run's
// request is not finished; postOverdueReplies tries again if it stays missing.

// owedFinalReply returns the comment the platform has to post for a completed
// issue run, or "" when the run owes none: the agent commented during the run,
// or had nothing to say.
func owedFinalReply(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (string, error) {
	if !task.IssueID.Valid {
		return "", nil
	}
	commented, err := q.HasAgentCommentedSince(ctx, db.HasAgentCommentedSinceParams{
		IssueID:  task.IssueID,
		AuthorID: task.AgentID,
		Since:    task.StartedAt,
	})
	if err != nil {
		return "", fmt.Errorf("check agent comments: %w", err)
	}
	if commented {
		return "", nil
	}
	noAction, err := HasSquadLeaderNoActionEvaluationForTask(ctx, q, task)
	if err != nil {
		return "", fmt.Errorf("check squad leader no_action: %w", err)
	}
	if noAction {
		return "", nil
	}
	// A scheduled check or repeating raw-event wakeup that found nothing worth a
	// reply ends with a check-in instead of a comment (see
	// IssueWakeupService.CheckIn), unless a follow-up comment was appended to
	// the running turn.
	if HasWakeupCheckin(task) {
		steered, err := q.TaskHasSupplement(ctx, task.ID)
		if err != nil {
			return "", fmt.Errorf("check task supplements: %w", err)
		}
		if !steered {
			return "", nil
		}
	}
	return finalReplyFromOutput(task), nil
}

// finalReplyFromOutput turns a run's final output into a comment body. "" means
// there is nothing worth posting.
func finalReplyFromOutput(task db.AgentTaskQueue) string {
	var payload protocol.TaskCompletedPayload
	if err := json.Unmarshal(task.Result, &payload); err != nil || payload.Output == "" {
		return ""
	}
	// An agent that emitted its whole answer as one escaped blob gets its
	// literal `\n` decoded; formatted output is stored verbatim. See
	// util.DecodeEscapedAgentOutput for the exact contract.
	body := util.DecodeEscapedAgentOutput(payload.Output)
	if task.TriggerCommentID.Valid && isTrivialDoneOutput(body) {
		slog.Warn("suppressing trivial comment-trigger fallback output",
			"task_id", util.UUIDToString(task.ID),
			"issue_id", util.UUIDToString(task.IssueID),
			"agent_id", util.UUIDToString(task.AgentID),
		)
		return ""
	}
	// Redact first, then bound: a runaway raw-stream Output (GH #5455) must
	// never reach the issue thread, even as a clipped excerpt.
	return truncateFallbackCommentBody(redact.Prose(body), maxSynthesizedFallbackCommentRunes)
}

// reserveFinalReply records that the platform still has to post a completed
// run's final reply, and returns the comment id it will have. The id is what
// keeps two servers from both posting it.
func reserveFinalReply(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (pgtype.UUID, error) {
	request, err := q.GetTaskRequest(ctx, task.ID)
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("find the run's request: %w", err)
	}
	id := dbid.NewV7()
	if err := q.InsertOwedReply(ctx, db.InsertOwedReplyParams{
		IssueID: task.IssueID, CommentID: id, RequestTaskID: request, TaskID: task.ID, CompletedAt: task.CompletedAt,
	}); err != nil {
		return pgtype.UUID{}, fmt.Errorf("reserve final reply: %w", err)
	}
	return id, nil
}

// postFinalReply posts a run's final reply under its reserved id and starts
// whoever it mentions. TriggerCommentID threads it under the comment that
// started the run; for an assignment it is NULL and the reply is top-level.
func (s *TaskService) postFinalReply(ctx context.Context, task db.AgentTaskQueue, id pgtype.UUID, content string) {
	issue, comment, created := s.createAgentCommentWithID(ctx, id, task.IssueID, task.AgentID, content, "comment", task.TriggerCommentID, task.ID)
	if !created {
		slog.Warn("final reply was not posted; the issue notify sweep tries again",
			"task_id", util.UUIDToString(task.ID),
			"issue_id", util.UUIDToString(task.IssueID),
		)
		return
	}
	if s.CommentTriggers != nil {
		s.CommentTriggers.DispatchSynthesizedCommentTriggers(ctx, issue, comment)
	}
}

// RetryFinalReply posts a reserved final reply that is overdue. A run that is
// gone owes nothing any more.
func (s *TaskService) RetryFinalReply(ctx context.Context, owed db.IssuePendingReport) error {
	task, err := s.Queries.GetAgentTask(ctx, owed.OwedByTaskID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	content := ""
	if err == nil {
		content = finalReplyFromOutput(task)
	}
	if content == "" {
		return s.Queries.DeletePendingReport(ctx, db.DeletePendingReportParams{IssueID: owed.IssueID, CommentID: owed.CommentID})
	}
	s.postFinalReply(ctx, task, owed.CommentID, content)
	return nil
}
