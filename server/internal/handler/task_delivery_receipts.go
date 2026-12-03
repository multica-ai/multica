package handler

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/util"
)

type taskDeliveryReceiptResponse struct {
	IdempotencyKey string  `json:"idempotency_key"`
	Kind           string  `json:"kind"`
	State          string  `json:"state"`
	ResultID       *string `json:"result_id,omitempty"`
	Attempts       int32   `json:"attempts"`
	LastError      string  `json:"last_error,omitempty"`
}

// GetTaskDeliveryReceipts is the read-only receipt endpoint used by a task
// token after a write response was lost. It deliberately returns metadata only:
// delivery payloads and fingerprints are not exposed to a run.
func (h *Handler) GetTaskDeliveryReceipts(w http.ResponseWriter, r *http.Request) {
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	if _, _, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId")); !ok {
		return
	}
	rows, err := h.Queries.ListTaskDeliveryIntents(r.Context(), taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusOK, []taskDeliveryReceiptResponse{})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task delivery receipts")
		return
	}
	resp := make([]taskDeliveryReceiptResponse, 0, len(rows))
	for _, row := range rows {
		item := taskDeliveryReceiptResponse{
			IdempotencyKey: row.IdempotencyKey,
			Kind:           row.Kind,
			State:          row.State,
			Attempts:       row.Attempts,
		}
		if row.ResultID.Valid {
			resultID := util.UUIDToString(row.ResultID)
			item.ResultID = &resultID
		}
		if row.LastError.Valid {
			item.LastError = row.LastError.String
		}
		resp = append(resp, item)
	}
	writeJSON(w, http.StatusOK, resp)
}
