package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type chatSessionBatchScope struct {
	workspaceID     string
	userID          string
	workspaceUUID   pgtype.UUID
	userUUID        pgtype.UUID
	allowedAgentIDs []pgtype.UUID
}

type chatSessionsBatchResponse struct {
	Count                int      `json:"count"`
	IDs                  []string `json:"ids"`
	ProtectedCount       *int     `json:"protected_count,omitempty"`
	CancelledWakeupCount *int     `json:"cancelled_wakeup_count,omitempty"`
}

type batchUnarchiveChatSessionsRequest struct {
	SessionIDs []string `json:"session_ids"`
}

type chatSessionStatusRow struct {
	ID        pgtype.UUID
	UpdatedAt pgtype.Timestamptz
}

// resolveChatSessionBatchScope validates creator/human ownership and precomputes
// agent visibility predicates so bulk SQL mutations enforce the exact same
// visibility boundaries as ListChatSessions.
func (h *Handler) resolveChatSessionBatchScope(w http.ResponseWriter, r *http.Request) (chatSessionBatchScope, bool) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return chatSessionBatchScope{}, false
	}
	workspaceID := ctxWorkspaceID(r.Context())
	if !h.requireChatOwnerAccess(w, r, userID, workspaceID) {
		return chatSessionBatchScope{}, false
	}
	workspaceUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return chatSessionBatchScope{}, false
	}
	userUUID, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return chatSessionBatchScope{}, false
	}
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return chatSessionBatchScope{}, false
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	allowed, ok := h.accessibleAgentIDs(r.Context(), workspaceID, actorType, actorID, member.Role)
	if !ok {
		writeError(w, http.StatusInternalServerError, "failed to resolve agent access")
		return chatSessionBatchScope{}, false
	}
	allowedAgentIDs := make([]pgtype.UUID, 0, len(allowed))
	for idStr := range allowed {
		idUUID, err := util.ParseUUID(idStr)
		if err != nil {
			continue
		}
		allowedAgentIDs = append(allowedAgentIDs, idUUID)
	}
	return chatSessionBatchScope{
		workspaceID:     workspaceID,
		userID:          userID,
		workspaceUUID:   workspaceUUID,
		userUUID:        userUUID,
		allowedAgentIDs: allowedAgentIDs,
	}, true
}

func chatBatchIntPtr(v int) *int {
	return &v
}

func (h *Handler) countProtectedActiveSessions(r *http.Request, scope chatSessionBatchScope) *int {
	if len(scope.allowedAgentIDs) == 0 {
		return chatBatchIntPtr(0)
	}
	count, err := h.Queries.CountProtectedActiveChatSessions(r.Context(), db.CountProtectedActiveChatSessionsParams{
		WorkspaceID:     scope.workspaceUUID,
		CreatorID:       scope.userUUID,
		AllowedAgentIds: scope.allowedAgentIDs,
	})
	if err != nil {
		slog.Warn("chat batch: count protected active sessions failed", append(logger.RequestAttrs(r), "error", err)...)
		return nil
	}
	return chatBatchIntPtr(int(count))
}

func (h *Handler) finishChatSessionBatchStatus(
	w http.ResponseWriter,
	r *http.Request,
	scope chatSessionBatchScope,
	rows []chatSessionStatusRow,
	targetStatus string,
	protectedCount *int,
) {
	if len(rows) == 0 {
		resp := chatSessionsBatchResponse{Count: 0, IDs: []string{}, ProtectedCount: protectedCount}
		if targetStatus == "archived" {
			resp.CancelledWakeupCount = chatBatchIntPtr(0)
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	ids := make([]string, len(rows))
	cancelledWakeups := 0
	for i, row := range rows {
		ids[i] = uuidToString(row.ID)
		if targetStatus == "archived" && h.TaskService != nil {
			cancelledWakeups += h.chatWakeups().EndForArchivedSession(r.Context(), row.ID)
		}
	}
	h.publishChat(protocol.EventChatSessionsBatchUpdated, scope.workspaceID, "member", scope.userID, "", protocol.ChatSessionsBatchUpdatedPayload{
		ChatSessionIDs: ids,
		Status:         targetStatus,
		UpdatedAt:      timestampToString(rows[0].UpdatedAt),
	})
	resp := chatSessionsBatchResponse{
		Count:          len(ids),
		IDs:            ids,
		ProtectedCount: protectedCount,
	}
	if targetStatus == "archived" {
		resp.CancelledWakeupCount = chatBatchIntPtr(cancelledWakeups)
	}
	writeJSON(w, http.StatusOK, resp)
}

// MarkAllChatSessionsRead handles POST /api/chat/sessions/mark-all-read.
func (h *Handler) MarkAllChatSessionsRead(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.resolveChatSessionBatchScope(w, r)
	if !ok {
		return
	}
	if len(scope.allowedAgentIDs) == 0 {
		writeJSON(w, http.StatusOK, chatSessionsBatchResponse{Count: 0, IDs: []string{}})
		return
	}
	updatedIDs, err := h.Queries.MarkAllChatSessionsRead(r.Context(), db.MarkAllChatSessionsReadParams{
		WorkspaceID:     scope.workspaceUUID,
		CreatorID:       scope.userUUID,
		AllowedAgentIds: scope.allowedAgentIDs,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to mark chat sessions as read")
		return
	}
	if len(updatedIDs) == 0 {
		writeJSON(w, http.StatusOK, chatSessionsBatchResponse{Count: 0, IDs: []string{}})
		return
	}
	ids := make([]string, len(updatedIDs))
	for i, id := range updatedIDs {
		ids[i] = uuidToString(id)
	}
	h.publishChat(protocol.EventChatSessionsBatchRead, scope.workspaceID, "member", scope.userID, "", protocol.ChatSessionsBatchReadPayload{
		ChatSessionIDs: ids,
	})
	writeJSON(w, http.StatusOK, chatSessionsBatchResponse{Count: len(ids), IDs: ids})
}

// ArchiveAllChatSessions handles POST /api/chat/sessions/archive-all.
// Protected sessions (pinned, active/queued run, or actively channel-bound)
// are preserved untouched in the active list.
func (h *Handler) ArchiveAllChatSessions(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.resolveChatSessionBatchScope(w, r)
	if !ok {
		return
	}
	if len(scope.allowedAgentIDs) == 0 {
		writeJSON(w, http.StatusOK, chatSessionsBatchResponse{
			Count:                0,
			IDs:                  []string{},
			ProtectedCount:       chatBatchIntPtr(0),
			CancelledWakeupCount: chatBatchIntPtr(0),
		})
		return
	}
	updated, err := h.Queries.ArchiveAllChatSessions(r.Context(), db.ArchiveAllChatSessionsParams{
		WorkspaceID:     scope.workspaceUUID,
		CreatorID:       scope.userUUID,
		AllowedAgentIds: scope.allowedAgentIDs,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to archive chat sessions")
		return
	}
	rows := make([]chatSessionStatusRow, len(updated))
	for i, item := range updated {
		rows[i] = chatSessionStatusRow{ID: item.ID, UpdatedAt: item.UpdatedAt}
	}
	protectedCount := h.countProtectedActiveSessions(r, scope)
	h.finishChatSessionBatchStatus(w, r, scope, rows, "archived", protectedCount)
}

// ArchiveAllReadChatSessions handles POST /api/chat/sessions/archive-all-read.
// Protected sessions (pinned, active/queued run, or actively channel-bound)
// are preserved untouched in the active list.
func (h *Handler) ArchiveAllReadChatSessions(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.resolveChatSessionBatchScope(w, r)
	if !ok {
		return
	}
	if len(scope.allowedAgentIDs) == 0 {
		writeJSON(w, http.StatusOK, chatSessionsBatchResponse{
			Count:                0,
			IDs:                  []string{},
			ProtectedCount:       chatBatchIntPtr(0),
			CancelledWakeupCount: chatBatchIntPtr(0),
		})
		return
	}
	updated, err := h.Queries.ArchiveAllReadChatSessions(r.Context(), db.ArchiveAllReadChatSessionsParams{
		WorkspaceID:     scope.workspaceUUID,
		CreatorID:       scope.userUUID,
		AllowedAgentIds: scope.allowedAgentIDs,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to archive read chat sessions")
		return
	}
	rows := make([]chatSessionStatusRow, len(updated))
	for i, item := range updated {
		rows[i] = chatSessionStatusRow{ID: item.ID, UpdatedAt: item.UpdatedAt}
	}
	protectedCount := h.countProtectedActiveSessions(r, scope)
	h.finishChatSessionBatchStatus(w, r, scope, rows, "archived", protectedCount)
}

// BatchUnarchiveChatSessions handles POST /api/chat/sessions/batch-unarchive
// so the Undo toast can atomically restore an archive batch without clobbering
// prior unread state.
func (h *Handler) BatchUnarchiveChatSessions(w http.ResponseWriter, r *http.Request) {
	scope, ok := h.resolveChatSessionBatchScope(w, r)
	if !ok {
		return
	}
	var req batchUnarchiveChatSessionsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.SessionIDs) == 0 {
		writeError(w, http.StatusBadRequest, "session_ids is required")
		return
	}
	sessionUUIDs := make([]pgtype.UUID, 0, len(req.SessionIDs))
	seen := make(map[pgtype.UUID]struct{}, len(req.SessionIDs))
	for _, rawID := range req.SessionIDs {
		parsed, ok := parseUUIDOrBadRequest(w, rawID, "session id")
		if !ok {
			return
		}
		if _, dup := seen[parsed]; dup {
			continue
		}
		seen[parsed] = struct{}{}
		sessionUUIDs = append(sessionUUIDs, parsed)
	}
	if len(scope.allowedAgentIDs) == 0 {
		writeJSON(w, http.StatusOK, chatSessionsBatchResponse{Count: 0, IDs: []string{}})
		return
	}
	updated, err := h.Queries.BatchUnarchiveChatSessions(r.Context(), db.BatchUnarchiveChatSessionsParams{
		WorkspaceID:     scope.workspaceUUID,
		CreatorID:       scope.userUUID,
		SessionIds:      sessionUUIDs,
		AllowedAgentIds: scope.allowedAgentIDs,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to unarchive chat sessions")
		return
	}
	rows := make([]chatSessionStatusRow, len(updated))
	for i, item := range updated {
		rows[i] = chatSessionStatusRow{ID: item.ID, UpdatedAt: item.UpdatedAt}
	}
	h.finishChatSessionBatchStatus(w, r, scope, rows, "active", nil)
}
