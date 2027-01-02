package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/google/uuid"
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
	// Explicit replies own the IDs reserved by their individual CLI keys.
	id, parentID pgtype.UUID
}

// TaskReplyTarget binds a draft to the original claim. A coalesced
// comment outside the delivered batch belongs to a later run.
func TaskReplyTarget(task db.AgentTaskQueue, draft protocol.PendingIssueReply) (pgtype.UUID, bool) {
	if !task.IssueID.Valid || draft.IssueID != util.UUIDToString(task.IssueID) {
		return pgtype.UUID{}, false
	}
	if draft.ParentID == util.UUIDToString(task.TriggerCommentID) {
		return task.TriggerCommentID, true
	}
	for _, parent := range task.CoalescedCommentIds {
		if parent.Valid && draft.ParentID == util.UUIDToString(parent) && slices.Contains(task.DeliveredCommentIds, parent) {
			return parent, true
		}
	}
	return pgtype.UUID{}, false
}

// Keep the reply out of run history. A failed comment write can be retried
// from the private reservation until posting it or clearing the transcript.
func reserveCompletionReplies(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, pending []protocol.PendingIssueReply) ([]issueReply, error) {
	if len(pending) == 0 {
		body, err := owedFinalReply(ctx, q, task)
		if err != nil || body == "" {
			return nil, err
		}
		return []issueReply{{content: body}}, reserveFinalReply(ctx, q, task)
	}
	noAction, err := HasSquadLeaderNoActionEvaluationForTask(ctx, q, task)
	if err != nil || noAction || !task.IssueID.Valid {
		return nil, err
	}
	issue, err := q.GetIssue(ctx, task.IssueID)
	if err != nil {
		return nil, err
	}
	var replies []issueReply
	for _, draft := range pending {
		parent, covered := TaskReplyTarget(task, draft)
		if !covered {
			continue
		}
		id := dbid.NewV7()
		claimed, err := q.ClaimCommentIdempotencyReceipt(ctx, db.ClaimCommentIdempotencyReceiptParams{
			WorkspaceID: issue.WorkspaceID, ActorType: "agent", ActorID: task.AgentID,
			IdempotencyKey: draft.IdempotencyKey, IssueID: task.IssueID, CommentID: id,
			RequestFingerprint: CommentTargetFingerprint(task.IssueID, parent, "comment"),
		})
		if err != nil {
			return nil, err
		}
		if claimed == 0 {
			// The POST committed first. Only this receipt is entitled to
			// complete an interrupted handoff once the task is terminal.
			if err := q.ConfirmTaskCommentHandoff(ctx, db.ConfirmTaskCommentHandoffParams{
				WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, AgentID: task.AgentID, TaskID: task.ID,
				IdempotencyKey: draft.IdempotencyKey, ParentID: parent, Content: draft.Content,
			}); err != nil {
				return nil, err
			}
			continue
		}
		reserved, err := q.ReserveTaskComment(ctx, db.ReserveTaskCommentParams{
			WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, TaskID: task.ID, CommentID: id, ParentID: parent, Draft: draft.Content,
		})
		if err != nil {
			return nil, err
		}
		if reserved == 0 {
			continue // Deleted parent. Keep the receipt, never the draft.
		}
		if err := reserveReply(ctx, q, task, id); err != nil {
			return nil, err
		}
		replies = append(replies, issueReply{content: draft.Content, id: id, parentID: parent})
	}
	return replies, nil
}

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

// FinalReplyID gives a provider summary a stable ID across retries.
func FinalReplyID(taskID pgtype.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: uuid.NewSHA1(taskID.Bytes, []byte("final reply")), Valid: true}
}

// reserveFinalReply records that the platform still has to post a completed
// run's final reply. A run that is reserved already stays as it is.
func reserveFinalReply(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) error {
	return reserveReply(ctx, q, task, FinalReplyID(task.ID))
}

func reserveReply(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, id pgtype.UUID) error {
	request, err := q.GetTaskRequest(ctx, task.ID)
	if err != nil {
		return fmt.Errorf("find the run's request: %w", err)
	}
	if err := q.InsertOwedReply(ctx, db.InsertOwedReplyParams{
		IssueID: task.IssueID, CommentID: id, RequestTaskID: request, TaskID: task.ID,
		CompletedAt: task.CompletedAt, Recovered: id != FinalReplyID(task.ID),
	}); err != nil {
		return fmt.Errorf("reserve final reply: %w", err)
	}
	return nil
}

// A provider summary follows the trigger. A CLI reply keeps its exact parent.
func (s *TaskService) postFinalReply(ctx context.Context, task db.AgentTaskQueue, reply issueReply) {
	var source pgtype.Text
	id, parent := FinalReplyID(task.ID), task.TriggerCommentID
	if reply.id.Valid {
		id, parent = reply.id, reply.parentID
		source = pgtype.Text{String: RecoveredReplySource, Valid: true}
	}
	created := s.saveAgentComment(ctx, db.CreateCommentParams{
		ActorSource:  source,
		ID:           id,
		IssueID:      task.IssueID,
		AuthorID:     task.AgentID,
		Content:      reply.content,
		Type:         "comment",
		ParentID:     parent,
		SourceTaskID: task.ID,
	}, func(ctx context.Context, issue db.Issue, params db.CreateCommentParams) (created db.CreateCommentRow, err error) {
		if err := s.runInTx(ctx, func(q *db.Queries) error {
			if created, err = q.CreateComment(ctx, params); err != nil {
				return err
			}
			if reply.id.Valid {
				rows, err := q.FinishTaskCommentDraft(ctx, db.FinishTaskCommentDraftParams{
					WorkspaceID: issue.WorkspaceID, TaskID: task.ID, CommentID: params.ID, Revision: created.Revision,
				})
				if err != nil {
					return err
				}
				if rows == 0 {
					return pgx.ErrNoRows
				}
			}
			key := db.MarkOwedReplyPostedParams{IssueID: params.IssueID, CommentID: params.ID}
			request, err := q.MarkOwedReplyPosted(ctx, key)
			if reply.id.Valid && errors.Is(err, pgx.ErrNoRows) {
				// An older sweep can discard the reservation after a progress
				// comment. Only the transaction consuming the private draft
				// may restore it. Purged and already delivered replies cannot.
				if err := reserveReply(ctx, q, task, params.ID); err != nil {
					return err
				}
				request, err = q.MarkOwedReplyPosted(ctx, key)
			}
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
	owed, err := s.Queries.IsReplyOwed(ctx, db.IsReplyOwedParams{WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, CommentID: reply.ID})
	if err != nil {
		slog.Warn("final reply: check reservation failed", "comment_id", util.UUIDToString(reply.ID), "error", err)
	}
	if err == nil && !owed {
		return // Handled already, by the sweep of another server.
	}
	s.CommentTriggers.DispatchSynthesizedCommentTriggers(ctx, issue, reply)
}

// RetryPendingIssueReply checks the specific reservation before falling back
// to a legacy report. An earlier progress update cannot satisfy a CLI reply.
func (s *TaskService) RetryPendingIssueReply(ctx context.Context, owed db.IssuePendingReport) (bool, error) {
	delivery, err := s.Queries.GetTaskCommentDelivery(ctx, db.GetTaskCommentDeliveryParams{
		WorkspaceID: owed.WorkspaceID, IssueID: owed.IssueID, TaskID: owed.OwedByTaskID, CommentID: owed.CommentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, s.RetryTaskCommentDraft(ctx, delivery)
}

// RetryTaskCommentDraft also covers a draft whose report an older server
// mistook for an existing comment during an upgrade.
func (s *TaskService) RetryTaskCommentDraft(ctx context.Context, delivery db.TaskCommentDelivery) error {
	if !delivery.Draft.Valid {
		return nil
	}
	task, err := s.Queries.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{
		ID: delivery.TaskID, WorkspaceID: delivery.WorkspaceID,
	})
	if err != nil || task.IssueID != delivery.IssueID || task.Status != "completed" || task.TranscriptPurgedAt.Valid {
		return err
	}
	s.postFinalReply(ctx, task, issueReply{content: delivery.Draft.String, id: delivery.CommentID, parentID: delivery.ParentID})
	return nil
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
		reply.content = finalReplyFromOutput(task)
	}
	if reply.content == "" {
		_, err := s.Queries.DropUnpostedReply(ctx, db.DropUnpostedReplyParams{IssueID: owed.IssueID, CommentID: owed.CommentID})
		return err
	}
	s.postFinalReply(ctx, task, reply)
	return nil
}
