package handler

import (
	"net/http"

	"github.com/multica-ai/multica/server/internal/integrations/lark"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type taskFeishuSourceResponse struct {
	*protocol.FeishuSource
	TaskID         string `json:"task_id"`
	ChatSessionID  string `json:"chat_session_id"`
	InstallationID string `json:"installation_id"`
	RouteRevision  int64  `json:"route_revision"`
}

// GetTaskFeishuSource returns the frozen trigger for a readable Feishu chat
// task only while the route is current and its input has a single sender.
func (h *Handler) GetTaskFeishuSource(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	task, ok := h.loadTaskForUser(w, r)
	if !ok {
		return
	}
	if !task.ChatSessionID.Valid || !task.ChatInputTaskID.Valid {
		writeError(w, http.StatusNotFound, "task source not found")
		return
	}
	delivery, err := h.Queries.GetFeishuTaskSourceDelivery(r.Context(), db.GetFeishuTaskSourceDeliveryParams{
		TaskID:      task.ID,
		WorkspaceID: parseUUIDOrInvalid(middleware.WorkspaceIDFromContext(r.Context())),
	})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "task source not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load task source")
		return
	}
	source := lark.TaskSource(delivery)
	if source == nil || source.ChatType == "" || source.MessageID == "" || source.SenderOpenID == "" {
		writeError(w, http.StatusNotFound, "task source not found")
		return
	}
	writeJSON(w, http.StatusOK, taskFeishuSourceResponse{
		FeishuSource:   source,
		TaskID:         uuidToString(task.ID),
		ChatSessionID:  uuidToString(task.ChatSessionID),
		InstallationID: uuidToString(delivery.InstallationID),
		RouteRevision:  delivery.RouteRevision,
	})
}
