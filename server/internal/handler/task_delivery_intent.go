package handler

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var errTaskDeliveryAlreadyDelivered = errors.New("task delivery already delivered")

func (h *Handler) registerTaskDelivery(w http.ResponseWriter, r *http.Request, issue db.Issue, taskID pgtype.UUID, key, kind string, payload any) (db.TaskDeliveryIntent, bool) {
	body, err := json.Marshal(payload)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode task delivery")
		return db.TaskDeliveryIntent{}, false
	}
	fingerprint := sha256.Sum256(body)
	intent, err := h.Queries.RegisterTaskDeliveryIntent(r.Context(), db.RegisterTaskDeliveryIntentParams{
		WorkspaceID: issue.WorkspaceID, IdempotencyKey: key, TaskID: taskID, IssueID: issue.ID,
		Kind: kind, Fingerprint: fingerprint[:], Payload: body,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusUnprocessableEntity, "Idempotency-Key was already used for a different task delivery")
		return db.TaskDeliveryIntent{}, false
	}
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "could not register task delivery; check its receipt before retrying")
		return db.TaskDeliveryIntent{}, false
	}
	return intent, true
}

func lockCommentDelivery(ctx context.Context, q *db.Queries, intent *db.TaskDeliveryIntent) error {
	if intent == nil {
		return nil
	}
	row, err := q.LockTaskDeliveryIntent(ctx, db.LockTaskDeliveryIntentParams{
		WorkspaceID: intent.WorkspaceID, IdempotencyKey: intent.IdempotencyKey,
	})
	if err != nil {
		return err
	}
	if row.State == "delivered" {
		intent.ResultID = row.ResultID
		return errTaskDeliveryAlreadyDelivered
	}
	return nil
}

func deliverCommentIntent(ctx context.Context, q *db.Queries, intent *db.TaskDeliveryIntent, commentID pgtype.UUID) error {
	if intent == nil {
		return nil
	}
	return q.DeliverTaskDeliveryIntent(ctx, db.DeliverTaskDeliveryIntentParams{
		WorkspaceID: intent.WorkspaceID, IdempotencyKey: intent.IdempotencyKey, ResultID: commentID,
	})
}
