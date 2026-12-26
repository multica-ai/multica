package handler

import (
	"log/slog"
	"net/http"
)

// GetTaskUsageByUser returns one run's token usage to a member who may read
// the run, in the same per-(provider, model) shape the issue execution log
// hydrates. The transcript dialog asks for it when the surface that opened it
// did not carry usage (Recent work, Now, Autopilot, Wakeups), so list
// endpoints keep usage opt-in and pay nothing for it on refresh.
//
// It reads the primary: the dialog refetches on task:usage, and a replica
// that has not caught up would answer with the totals the event replaced.
// A run with no recorded usage answers 200 with an empty list.
func (h *Handler) GetTaskUsageByUser(w http.ResponseWriter, r *http.Request) {
	task, ok := h.loadTaskForUser(w, r)
	if !ok {
		return
	}
	rows, err := h.Queries.GetTaskUsage(r.Context(), task.ID)
	if err != nil {
		slog.Warn("load task usage failed", "task_id", uuidToString(task.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load task usage")
		return
	}
	byTask := make(map[string][]TaskUsageData, 1)
	for _, row := range rows {
		appendTaskUsage(byTask, row.TaskID, row.Provider, row.Model,
			row.InputTokens, row.OutputTokens, row.CacheReadTokens,
			row.CacheWriteTokens, row.CostUsdTicks, row.CreditsMicros)
	}
	usage := byTask[uuidToString(task.ID)]
	if usage == nil {
		usage = []TaskUsageData{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"usage": usage})
}
