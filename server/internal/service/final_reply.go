package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
// The transaction that writes the comment closes the reservation, so a reply is
// written once, whoever tries and whatever happens to the comment afterwards.

// owedFinalReply returns the comment the platform has to post for a completed
// issue run, or "" when the run owes none: the agent commented during the run,
// or had nothing to say.
func owedFinalReply(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (string, error) {
	if !task.IssueID.Valid {
		return "", nil
	}
	commented, err := q.HasRunCommented(ctx, db.HasRunCommentedParams{
		IssueID:  task.IssueID,
		AuthorID: task.AgentID,
		TaskID:   task.ID,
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

// FinalReplyID is the comment id of a run's final reply. Being derived from the
// run, it leaves no room for a second reservation or a second reply.
func FinalReplyID(taskID pgtype.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: uuid.NewSHA1(taskID.Bytes, []byte("final reply")), Valid: true}
}

// reserveFinalReply records that the platform still has to post a completed
// run's final reply. A run that is reserved already stays as it is.
func reserveFinalReply(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) error {
	request, err := q.GetTaskRequest(ctx, task.ID)
	if err != nil {
		return fmt.Errorf("find the run's request: %w", err)
	}
	if err := q.InsertOwedReply(ctx, db.InsertOwedReplyParams{
		IssueID: task.IssueID, CommentID: FinalReplyID(task.ID), RequestTaskID: request, TaskID: task.ID, CompletedAt: task.CompletedAt,
	}); err != nil {
		return fmt.Errorf("reserve final reply: %w", err)
	}
	return nil
}

// postFinalReply posts a run's reserved final reply. TriggerCommentID threads it
// under the comment that started the run; for an assignment it is NULL and the
// reply is top-level.
func (s *TaskService) postFinalReply(ctx context.Context, task db.AgentTaskQueue, content string) {
	created := s.saveAgentComment(ctx, db.CreateCommentParams{
		ID:           FinalReplyID(task.ID),
		IssueID:      task.IssueID,
		AuthorID:     task.AgentID,
		Content:      content,
		Type:         "comment",
		ParentID:     task.TriggerCommentID,
		SourceTaskID: task.ID,
	}, func(ctx context.Context, issue db.Issue, params db.CreateCommentParams) (created db.CreateCommentRow, err error) {
		if err := s.runInTx(ctx, func(q *db.Queries) error {
			if created, err = q.CreateComment(ctx, params); err != nil {
				return err
			}
			if _, mirrorErr := q.MirrorCommentToChatSession(ctx, db.MirrorCommentToChatSessionParams{CommentID: created.ID}); mirrorErr != nil && !errors.Is(mirrorErr, pgx.ErrNoRows) {
				slog.Warn("mirror agent final reply to chat session failed", "comment_id", util.UUIDToString(created.ID), "error", mirrorErr)
			}
			request, err := q.MarkOwedReplyPosted(ctx, db.MarkOwedReplyPostedParams{IssueID: params.IssueID, CommentID: params.ID})
			if err != nil {
				return err
			}
			// The drafts before it go now, or they would come back if somebody
			// deletes the reply before it is handled.
			_, err = q.SupersedePendingReports(ctx, db.SupersedePendingReportsParams{
				IssueID: params.IssueID, RequestTaskID: request, RunIds: []pgtype.UUID{task.ID},
			})
			return err
		}); err != nil {
			return created, err
		}
		s.StartFinalReplyMentions(ctx, issue, created.Comment())
		return created, nil
	})
	if !created {
		slog.Warn("final reply was not posted; the issue notify sweep tries again if it is still owed",
			"task_id", util.UUIDToString(task.ID),
			"issue_id", util.UUIDToString(task.IssueID),
		)
	}
}

// StartFinalReplyMentions starts the agents a final reply mentions, before
// anyone is notified of it: whether an agent took over decides whether the reply
// is its request's result. The reservation is still there until then, so the
// sweep does this again if the server stops. An agent accepts a comment only
// once.
func (s *TaskService) StartFinalReplyMentions(ctx context.Context, issue db.Issue, reply db.Comment) {
	if s.CommentTriggers == nil {
		return
	}
	owed, err := s.Queries.IsReplyOwed(ctx, db.IsReplyOwedParams{IssueID: issue.ID, CommentID: reply.ID})
	if err != nil {
		slog.Warn("final reply: check reservation failed", "comment_id", util.UUIDToString(reply.ID), "error", err)
	}
	if err == nil && !owed {
		return // Handled already, by the sweep of another server.
	}
	s.CommentTriggers.DispatchSynthesizedCommentTriggers(ctx, issue, reply)
}

// RetryFinalReply posts a reserved final reply that was never written. A run that
// is gone owes nothing any more.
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
		_, err := s.Queries.DropUnpostedReply(ctx, db.DropUnpostedReplyParams{IssueID: owed.IssueID, CommentID: owed.CommentID})
		return err
	}
	s.postFinalReply(ctx, task, content)
	return nil
}
