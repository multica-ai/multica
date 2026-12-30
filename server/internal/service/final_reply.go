package service

import (
	"context"
	"crypto/sha256"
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

// CommentTargetFingerprint binds a create receipt to its issue, thread and type.
// Ordinary POSTs and a completion replay must agree on the same target.
func CommentTargetFingerprint(issueID, parentID pgtype.UUID, commentType string) []byte {
	payload, _ := json.Marshal(struct {
		IssueID  string `json:"issue_id"`
		ParentID string `json:"parent_id"`
		Type     string `json:"type"`
	}{util.UUIDToString(issueID), util.UUIDToString(parentID), commentType})
	sum := sha256.Sum256(payload)
	return sum[:]
}

// RecoveredReplySource distinguishes a CLI post from a synthesized summary.
// Only explicit posts use the normal implicit squad handoff.
const RecoveredReplySource = "cli"

type issueReply struct {
	content string
	// Only a comment the task CLI actually attempted has a key.
	key string
}

// completedOutput reads the terminal payload once. Bind the reply to the
// authoritative task even for callbacks already on disk during a restart.
func completedOutput(task db.AgentTaskQueue) protocol.TaskCompletedPayload {
	var result protocol.TaskCompletedPayload
	if json.Unmarshal(task.Result, &result) != nil {
		return protocol.TaskCompletedPayload{}
	}
	if reply := result.PendingIssueReply; reply != nil &&
		(!task.IssueID.Valid || reply.IssueID != util.UUIDToString(task.IssueID) || reply.ParentID != util.UUIDToString(task.TriggerCommentID)) {
		result.PendingIssueReply = nil
	}
	return result
}

// CommittedIssueReply returns the reply the winning completion recorded.
// A repeated callback can resume its handoff, never supply a new draft.
func CommittedIssueReply(task db.AgentTaskQueue, attempt *protocol.PendingIssueReply) *protocol.PendingIssueReply {
	if attempt == nil || task.Status != "completed" {
		return nil
	}
	reply := completedOutput(task).PendingIssueReply
	if reply == nil || reply.IdempotencyKey != attempt.IdempotencyKey || reply.IssueID != attempt.IssueID || reply.ParentID != attempt.ParentID {
		return nil
	}
	return reply
}

// reserveCompletionReply runs only on the transition to completed. A concurrent
// comment POST may still be committing. Claiming its key waits for that
// transaction and lets exactly one of the two writers reserve the reply.
func reserveCompletionReply(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (issueReply, error) {
	reply, err := owedFinalReply(ctx, q, task)
	if err != nil || reply.content == "" {
		return issueReply{}, err
	}
	if reply.key != "" {
		issue, err := q.GetIssue(ctx, task.IssueID)
		if err != nil {
			return issueReply{}, err
		}
		claimed, err := q.ClaimCommentIdempotencyReceipt(ctx, db.ClaimCommentIdempotencyReceiptParams{
			WorkspaceID: issue.WorkspaceID, ActorType: "agent", ActorID: task.AgentID,
			IdempotencyKey: reply.key, IssueID: task.IssueID, CommentID: FinalReplyID(task.ID),
			RequestFingerprint: CommentTargetFingerprint(task.IssueID, task.TriggerCommentID, "comment"),
		})
		if err != nil || claimed == 0 {
			return issueReply{}, err
		}
	}
	return reply, reserveFinalReply(ctx, q, task)
}

// owedFinalReply chooses a reply without writing anything. A specific CLI
// reply takes precedence over the provider's summary even after progress posts.
func owedFinalReply(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (issueReply, error) {
	if !task.IssueID.Valid {
		return issueReply{}, nil
	}
	result := completedOutput(task)
	if result.PendingIssueReply == nil {
		commented, err := q.HasRunCommented(ctx, db.HasRunCommentedParams{
			IssueID:  task.IssueID,
			AuthorID: task.AgentID,
			TaskID:   task.ID,
			Since:    task.StartedAt,
		})
		if err != nil {
			return issueReply{}, fmt.Errorf("check agent comments: %w", err)
		}
		if commented {
			return issueReply{}, nil
		}
	}
	noAction, err := HasSquadLeaderNoActionEvaluationForTask(ctx, q, task)
	if err != nil {
		return issueReply{}, fmt.Errorf("check squad leader no_action: %w", err)
	}
	if noAction {
		return issueReply{}, nil
	}
	// A scheduled check or repeating raw-event wakeup that found nothing worth a
	// reply ends with a check-in instead of a comment (see
	// IssueWakeupService.CheckIn), unless a follow-up comment was appended to
	// the running turn.
	if result.PendingIssueReply == nil && HasWakeupCheckin(task) {
		steered, err := q.TaskHasSupplement(ctx, task.ID)
		if err != nil {
			return issueReply{}, fmt.Errorf("check task supplements: %w", err)
		}
		if !steered {
			return issueReply{}, nil
		}
	}
	return finalReplyFromOutput(task, result), nil
}

func finalReplyFromOutput(task db.AgentTaskQueue, payload protocol.TaskCompletedPayload) issueReply {
	if reply := payload.PendingIssueReply; reply != nil {
		return issueReply{content: reply.Content, key: reply.IdempotencyKey}
	}
	if payload.Output == "" {
		return issueReply{}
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
		return issueReply{}
	}
	// Redact first, then bound: a runaway raw-stream Output (GH #5455) must
	// never reach the issue thread, even as a clipped excerpt.
	return issueReply{content: truncateFallbackCommentBody(redact.Prose(body), maxSynthesizedFallbackCommentRunes)}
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
func (s *TaskService) postFinalReply(ctx context.Context, task db.AgentTaskQueue, reply issueReply) {
	var source pgtype.Text
	if reply.key != "" {
		source = pgtype.Text{String: RecoveredReplySource, Valid: true}
	}
	created := s.saveAgentComment(ctx, db.CreateCommentParams{
		ActorSource:  source,
		ID:           FinalReplyID(task.ID),
		IssueID:      task.IssueID,
		AuthorID:     task.AgentID,
		Content:      reply.content,
		Type:         "comment",
		ParentID:     task.TriggerCommentID,
		SourceTaskID: task.ID,
	}, func(ctx context.Context, issue db.Issue, params db.CreateCommentParams) (created db.CreateCommentRow, err error) {
		if err := s.runInTx(ctx, func(q *db.Queries) error {
			if created, err = q.CreateComment(ctx, params); err != nil {
				return err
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

// RetryPendingIssueReply handles a reservation even when the agent posted
// earlier in the run. Return false for a legacy fallback that the sweeper
// may be able to match to a live comment under a different ID.
func (s *TaskService) RetryPendingIssueReply(ctx context.Context, task db.AgentTaskQueue) bool {
	result := completedOutput(task)
	if result.PendingIssueReply == nil {
		return false
	}
	s.postFinalReply(ctx, task, finalReplyFromOutput(task, result))
	return true
}

// RetryFinalReply posts a reserved final reply that was never written. A run that
// is gone owes nothing any more.
func (s *TaskService) RetryFinalReply(ctx context.Context, owed db.IssuePendingReport) error {
	task, err := s.Queries.GetAgentTask(ctx, owed.OwedByTaskID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var reply issueReply
	if err == nil {
		reply = finalReplyFromOutput(task, completedOutput(task))
	}
	if reply.content == "" {
		_, err := s.Queries.DropUnpostedReply(ctx, db.DropUnpostedReplyParams{IssueID: owed.IssueID, CommentID: owed.CommentID})
		return err
	}
	s.postFinalReply(ctx, task, reply)
	return nil
}
