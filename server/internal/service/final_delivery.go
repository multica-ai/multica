package service

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// FinalDeliveryEligible identifies delegated issue work from the claim row.
// Recovery runs cannot recursively wake their own coordinator.
func FinalDeliveryEligible(task db.AgentTaskQueue) bool {
	return task.IssueID.Valid && task.DelegatedFromTaskID.Valid &&
		!task.AutopilotRunID.Valid && !task.ChatSessionID.Valid && !task.DocID.Valid &&
		!(task.TriggerEvidenceKind.Valid && task.TriggerEvidenceKind.String == string(attribution.EvidenceDelegatedFailure))
}

// The task row scopes the receipt to a single execution. Carrying context
// into another attempt cannot transfer ownership of the original comment.
type finalDelivery struct {
	Comment   pgtype.UUID   `json:"comment_id"`
	Revision  int64         `json:"revision"`
	Delivered []pgtype.UUID `json:"delivered"`
	Coalesced []pgtype.UUID `json:"coalesced"`
	Trigger   pgtype.UUID   `json:"trigger"`
}

// RecordFinalDelivery commits the receipt and comment together. If a terminal
// transition won the race, roll back the post rather than acknowledge it.
func RecordFinalDelivery(ctx context.Context, tx pgx.Tx, c db.CreateCommentRow) (bool, error) {
	tag, err := tx.Exec(ctx, `
        UPDATE agent_task_queue
        SET context = COALESCE(context, '{}'::jsonb) || jsonb_build_object(
            'final_delivery', jsonb_build_object(
                'comment_id', $4::uuid, 'revision', $5::bigint,
                'trigger', trigger_comment_id, 'delivered', delivered_comment_ids,
                'coalesced', coalesced_comment_ids
            )
        )
        WHERE id = $1 AND agent_id = $2 AND issue_id = $3 AND status = 'running'
          AND delegated_from_task_id IS NOT NULL
          AND NOT (COALESCE(context, '{}'::jsonb) ? 'final_delivery')`,
		c.SourceTaskID, c.AuthorID, c.IssueID, c.ID, c.Revision)
	return tag.RowsAffected() == 1, err
}

// Only suppress the automatic coordinator wake. The run still failed, and
// neither a status change nor comment prose constitutes acceptance.
func deliveredBeforeFailure(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (bool, error) {
	switch taskfailure.Reason(task.FailureReason.String) {
	case taskfailure.ReasonAgentProcessFailure, taskfailure.ReasonAgentProviderNetwork,
		taskfailure.ReasonAgentProviderQuotaLimit, taskfailure.ReasonAgentProviderCapacityOrRateLimit:
	default:
		return false, nil
	}
	var stamp struct {
		Receipt *finalDelivery `json:"final_delivery"`
		Head    string         `json:"head_sha"`
	}
	if len(task.Context) == 0 || json.Unmarshal(task.Context, &stamp) != nil {
		return false, nil
	}
	r := stamp.Receipt
	if r == nil || !r.Comment.Valid || r.Trigger != task.TriggerCommentID ||
		!slices.Equal(r.Delivered, task.DeliveredCommentIds) || !slices.Equal(r.Coalesced, task.CoalescedCommentIds) {
		return false, nil
	}
	c, err := q.GetComment(ctx, r.Comment)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if c.DeletedAt.Valid || c.SourceTaskID != task.ID || c.IssueID != task.IssueID || c.AuthorType != "agent" || c.AuthorID != task.AgentID || c.Revision != r.Revision {
		return false, nil
	}
	// A linked candidate must still match the SHA pinned at enqueue.
	// Without a linked candidate, the task and input set identify the round.
	head, err := q.GetIssueReviewHeadSha(ctx, task.IssueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return stamp.Head == "", nil
	}
	return err == nil && head == stamp.Head, err
}
