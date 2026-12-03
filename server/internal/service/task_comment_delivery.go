package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// CommentReceiptFingerprint identifies the destination of a keyed comment.
// Keep the encoding stable for receipts written before completion replay existed.
func CommentReceiptFingerprint(issueID, parentID pgtype.UUID, commentType string) []byte {
	payload, _ := json.Marshal(struct {
		IssueID  string `json:"issue_id"`
		ParentID string `json:"parent_id"`
		Type     string `json:"type"`
	}{util.UUIDToString(issueID), util.UUIDToString(parentID), commentType})
	sum := sha256.Sum256(payload)
	return sum[:]
}

type pendingTaskCommentPayload struct {
	Content          string        `json:"content"`
	Type             string        `json:"type"`
	ParentID         pgtype.UUID   `json:"parent_id"`
	AttachmentIDs    []pgtype.UUID `json:"attachment_ids"`
	SuppressAgentIDs []pgtype.UUID `json:"suppress_agent_ids"`
}

var (
	errReplayAttachmentUnavailable = errors.New("comment attachment missing or no longer available")
	errReplayParentUnavailable     = errors.New("comment parent no longer available")
	errReplayReceiptMismatch       = errors.New("comment receipt belongs to a different destination")
)

// Replay runs after the completion commit. Bound the whole pass, including
// connection acquisition, so a backlog cannot delay completion indefinitely.
func (s *TaskService) retryPendingTaskCommentDeliveries(ctx context.Context, task db.AgentTaskQueue) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	intents, err := s.Queries.ListPendingTaskCommentDeliveries(ctx, task.ID)
	if err != nil {
		slog.Warn("could not list pending task comment deliveries", "task_id", util.UUIDToString(task.ID), "error", err)
		return
	}
	for _, intent := range intents {
		if ctx.Err() != nil {
			break
		}
		if err := s.deliverPendingTaskComment(ctx, task, intent); err != nil {
			slog.Warn("pending task comment replay failed", "task_id", util.UUIDToString(task.ID), "error", err)
			message := "completion replay failed"
			var pgErr *pgconn.PgError
			switch {
			case errors.Is(err, errReplayAttachmentUnavailable), errors.Is(err, errReplayParentUnavailable), errors.Is(err, errReplayReceiptMismatch):
				message = err.Error()
			case errors.As(err, &pgErr) && pgErr.Code == "55P03":
				message = "completion replay lock timed out (55P03)"
			case errors.Is(err, context.DeadlineExceeded):
				message = "completion replay deadline exceeded"
			}
			noteCtx, cancelNote := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
			noteErr := s.Queries.NoteTaskDeliveryFailure(noteCtx, db.NoteTaskDeliveryFailureParams{
				WorkspaceID: intent.WorkspaceID, IdempotencyKey: intent.IdempotencyKey,
				LastError: pgtype.Text{String: message, Valid: true},
			})
			cancelNote()
			if noteErr != nil {
				slog.Warn("could not record pending task comment replay error", "task_id", util.UUIDToString(task.ID), "error", noteErr)
			}
		}
	}
}

func (s *TaskService) deliverPendingTaskComment(ctx context.Context, task db.AgentTaskQueue, intent db.TaskDeliveryIntent) error {
	var payload pendingTaskCommentPayload
	if err := json.Unmarshal(intent.Payload, &payload); err != nil {
		return err
	}
	if payload.Content == "" {
		return errors.New("pending comment has no content")
	}
	if payload.Type == "" {
		payload.Type = "comment"
	}
	tx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT set_config('multica.actor_type','agent',true),set_config('multica.actor_id',$1,true),set_config('multica.source_task_id',$2,true)`, util.UUIDToString(task.AgentID), util.UUIDToString(task.ID)); err != nil {
		return err
	}
	q := s.Queries.WithTx(tx)
	// Match HTTP: intent -> receipt -> ownerless files -> issue -> children.
	locked, err := q.LockTaskDeliveryIntent(ctx, db.LockTaskDeliveryIntentParams{
		WorkspaceID: intent.WorkspaceID, IdempotencyKey: intent.IdempotencyKey,
	})
	if err != nil || locked.State != "pending" {
		return err
	}
	result := db.DeliverTaskDeliveryIntentParams{
		WorkspaceID: intent.WorkspaceID, IdempotencyKey: intent.IdempotencyKey, ResultID: dbid.NewV7(),
	}
	fingerprint := CommentReceiptFingerprint(intent.IssueID, payload.ParentID, payload.Type)
	claimed, err := q.ClaimCommentIdempotencyReceipt(ctx, db.ClaimCommentIdempotencyReceiptParams{
		WorkspaceID: intent.WorkspaceID, ActorType: "agent", ActorID: task.AgentID,
		IdempotencyKey: intent.IdempotencyKey, IssueID: intent.IssueID,
		CommentID: result.ResultID, RequestFingerprint: fingerprint,
	})
	if err != nil {
		return err
	}
	if claimed == 0 {
		receipt, err := q.GetCommentIdempotencyReceipt(ctx, db.GetCommentIdempotencyReceiptParams{
			WorkspaceID: intent.WorkspaceID, ActorType: "agent", ActorID: task.AgentID, IdempotencyKey: intent.IdempotencyKey,
		})
		if err != nil {
			return err
		}
		if receipt.IssueID != intent.IssueID || !bytes.Equal(receipt.RequestFingerprint, fingerprint) {
			return errReplayReceiptMismatch
		}
		// Even a deleted result is authoritative; it must not be recreated.
		result.ResultID = receipt.CommentID
		if err := q.DeliverTaskDeliveryIntent(ctx, result); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	var unboundIDs []pgtype.UUID
	if len(payload.AttachmentIDs) > 0 {
		unboundIDs, err = q.LockUnboundAttachmentsForCommentLink(ctx, db.LockUnboundAttachmentsForCommentLinkParams{
			WorkspaceID: intent.WorkspaceID, AttachmentIds: payload.AttachmentIDs,
			UploaderType: "agent", UploaderID: task.AgentID,
		})
		if err != nil {
			return err
		}
	}
	if _, err := q.LockIssueForWrite(ctx, db.LockIssueForWriteParams{ID: intent.IssueID, WorkspaceID: intent.WorkspaceID}); err != nil {
		return err
	}
	issue, err := q.GetIssue(ctx, intent.IssueID)
	if err != nil {
		return err
	}
	var rootComment *db.Comment
	if payload.ParentID.Valid {
		parent, err := q.GetComment(ctx, payload.ParentID)
		if err != nil || parent.IssueID != issue.ID {
			return errReplayParentUnavailable
		}
		root, err := q.GetThreadRoot(ctx, db.GetThreadRootParams{CommentID: payload.ParentID, WorkspaceID: issue.WorkspaceID})
		if err != nil {
			return err
		}
		rootComment = &root
	}
	created, err := q.CreateComment(ctx, db.CreateCommentParams{
		ID: result.ResultID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
		AuthorType: "agent", AuthorID: task.AgentID, Content: payload.Content,
		Type: payload.Type, ParentID: payload.ParentID, SourceTaskID: task.ID,
		SuppressedAgentIds: payload.SuppressAgentIDs,
	})
	if err != nil {
		return err
	}
	if len(payload.AttachmentIDs) > 0 {
		missing, err := LockCommentAttachments(ctx, q, issue.WorkspaceID, issue.ID, payload.AttachmentIDs, unboundIDs)
		if err != nil {
			return err
		}
		if missing.Valid {
			return errReplayAttachmentUnavailable
		}
		if err := q.LinkAttachmentsToComment(ctx, db.LinkAttachmentsToCommentParams{
			CommentID: created.ID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
			AttachmentIds: payload.AttachmentIDs, UploaderType: "agent", UploaderID: task.AgentID,
		}); err != nil {
			return err
		}
	}
	if err := q.DeliverTaskDeliveryIntent(ctx, result); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	s.publishAgentComment(ctx, issue, created, rootComment)
	return nil
}

// LockCommentAttachments pins issue-owned files and checks that all requested
// files remain eligible after locking the issue.
func LockCommentAttachments(ctx context.Context, qtx *db.Queries, workspaceID, issueID pgtype.UUID, ids, unboundIDs []pgtype.UUID) (missing pgtype.UUID, err error) {
	locked, err := qtx.LockAttachmentsForCommentLink(ctx, db.LockAttachmentsForCommentLinkParams{
		WorkspaceID:   workspaceID,
		IssueID:       issueID,
		AttachmentIds: ids,
	})
	if err != nil {
		return pgtype.UUID{}, err
	}
	have := make(map[pgtype.UUID]struct{}, len(locked)+len(unboundIDs))
	for _, id := range unboundIDs {
		have[id] = struct{}{}
	}
	for _, id := range locked {
		have[id] = struct{}{}
	}
	for _, id := range ids {
		if _, ok := have[id]; !ok {
			return id, nil
		}
	}
	return pgtype.UUID{}, nil
}
