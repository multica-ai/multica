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
var errTaskDeliveryNeedsReview = errors.New("task delivery needs review")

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

func lockTaskDelivery(ctx context.Context, q *db.Queries, intent *db.TaskDeliveryIntent) error {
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
	if row.State == "needs_review" {
		return errTaskDeliveryNeedsReview
	}
	return nil
}

func (h *Handler) writeTerminalStatusDelivery(w http.ResponseWriter, r *http.Request, state string, issue db.Issue) bool {
	switch state {
	case "needs_review":
		w.Header().Set("Task-Delivery-State", state)
		writeError(w, http.StatusConflict, "issue baseline changed; status delivery needs review")
	case "delivered":
		w.Header().Set("Task-Delivery-State", state)
		w.Header().Set(commentIdempotencyReplayedHeader, "true")
		h.writeIssueForCaller(w, r, issue)
	default:
		return false
	}
	return true
}

func deliverTaskIntent(ctx context.Context, q *db.Queries, intent *db.TaskDeliveryIntent, resultID pgtype.UUID) error {
	if intent == nil {
		return nil
	}
	return q.DeliverTaskDeliveryIntent(ctx, db.DeliverTaskDeliveryIntentParams{
		WorkspaceID: intent.WorkspaceID, IdempotencyKey: intent.IdempotencyKey, ResultID: resultID,
	})
}
