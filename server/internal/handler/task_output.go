package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// RecoverTaskOutput requires access to the exact issue that owns the run.
// Delivery is authored by the recorded producer, never the recovery caller.
func (h *Handler) RecoverTaskOutput(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	var req struct {
		DryRun bool `json:"dry_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	task, err := h.Queries.GetAgentTask(r.Context(), taskID)
	if err != nil || task.IssueID != issue.ID {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if task.Status != "completed" {
		writeError(w, http.StatusConflict, "only completed task outputs can be recovered")
		return
	}
	out, err := h.TaskService.RecoverIssueTaskOutput(r.Context(), issue.ID, task.ID, req.DryRun)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		slog.Warn("task output recovery failed", "task_id", uuidToString(task.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to recover task output; retry without rerunning the agent")
		return
	}
	writeJSON(w, http.StatusOK, out)
}
