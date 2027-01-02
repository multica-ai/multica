package handler

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/integrations/dingtalk"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) BeginDingTalkScan(w http.ResponseWriter, r *http.Request) {
	if h.DingTalkScan == nil {
		writeFeatureDisabled(w, "dingtalk_scan_not_configured", "dingtalk scan setup not enabled")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	target, ok := h.authorizeDingTalkInstallTarget(w, r, true)
	if !ok {
		return
	}
	result, err := h.DingTalkScan.Begin(r.Context(), target)
	if err != nil {
		writeDingTalkScanError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) PollDingTalkScan(w http.ResponseWriter, r *http.Request) {
	if h.DingTalkScan == nil {
		writeFeatureDisabled(w, "dingtalk_scan_not_configured", "dingtalk scan setup not enabled")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	target, ok := h.authorizeDingTalkInstallTarget(w, r, true)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "sessionId"))
	if err != nil {
		writeError(w, http.StatusNotFound, "dingtalk scan session not found")
		return
	}
	status, installed, err := h.DingTalkScan.Poll(r.Context(), target, id.String())
	if err != nil {
		writeDingTalkScanError(w, err)
		return
	}
	if installed != nil {
		h.publishDingTalkInstallationCreated(*installed, uuidToString(target.InitiatorID))
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

// Cancel only the initiating user's authorization, not a connected robot.
func (h *Handler) CancelDingTalkScan(w http.ResponseWriter, r *http.Request) {
	if h.DingTalkScan == nil {
		writeFeatureDisabled(w, "dingtalk_scan_not_configured", "dingtalk scan setup not enabled")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	target, ok := h.authorizeDingTalkInstallTarget(w, r, true)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "sessionId"))
	if err != nil {
		writeError(w, http.StatusNotFound, "dingtalk scan session not found")
		return
	}
	if err := h.DingTalkScan.Cancel(r.Context(), target, id.String()); err != nil {
		writeDingTalkScanError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) authorizeDingTalkInstallTarget(w http.ResponseWriter, r *http.Request, requireActive bool) (dingtalk.ScanTarget, bool) {
	target := dingtalk.ScanTarget{}
	userID, ok := requireUserID(w, r)
	if !ok {
		return target, false
	}
	target.WorkspaceID, ok = parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return target, false
	}
	agentID := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if agentID == "" {
		writeError(w, http.StatusBadRequest, "agent_id is required")
		return target, false
	}
	target.AgentID, ok = parseUUIDOrBadRequest(w, agentID, "agent_id")
	if !ok {
		return target, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          target.AgentID,
		WorkspaceID: target.WorkspaceID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "agent not found in this workspace")
		return target, false
	}
	if !h.canManageAgent(w, r, agent) {
		return target, false
	}
	if requireActive && agent.ArchivedAt.Valid {
		writeError(w, http.StatusConflict, "archived agents cannot authorize DingTalk robots")
		return target, false
	}
	target.InitiatorID, ok = parseUUIDOrBadRequest(w, userID, "user id")
	return target, ok
}

func writeDingTalkScanError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, dingtalk.ErrScanSessionNotFound):
		writeError(w, http.StatusNotFound, "dingtalk scan session not found")
	case errors.Is(err, dingtalk.ErrAgentAlreadyConnected):
		writeError(w, http.StatusConflict, "this agent already has a connected DingTalk robot")
	case errors.Is(err, dingtalk.ErrScanBusy):
		writeError(w, http.StatusConflict, "dingtalk scan session busy; retry shortly")
	case errors.Is(err, dingtalk.ErrScanProvider):
		writeError(w, http.StatusBadGateway, "dingtalk robot registration is unavailable")
	default:
		writeError(w, http.StatusInternalServerError, "could not authorize the DingTalk robot")
	}
}
