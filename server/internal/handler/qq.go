package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/integrations/qq"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// QQInstallationResponse is the wire shape for a QQ bot installation. The
// encrypted AppSecret is intentionally absent; webhook_url is what the admin
// pastes into the QQ Open Platform console.
type QQInstallationResponse struct {
	ID              string `json:"id"`
	WorkspaceID     string `json:"workspace_id"`
	AgentID         string `json:"agent_id"`
	AppID           string `json:"app_id"`
	BotName         string `json:"bot_name"`
	InstallerUserID string `json:"installer_user_id"`
	Status          string `json:"status"`
	WebhookURL      string `json:"webhook_url"`
	InstalledAt     string `json:"installed_at"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

func qqInstallationToResponse(row db.ChannelInstallation) QQInstallationResponse {
	info := qq.DecodePublicConfig(row.Config)
	return QQInstallationResponse{
		ID:              uuidToString(row.ID),
		WorkspaceID:     uuidToString(row.WorkspaceID),
		AgentID:         uuidToString(row.AgentID),
		AppID:           info.AppID,
		BotName:         info.BotName,
		InstallerUserID: uuidToString(row.InstallerUserID),
		Status:          row.Status,
		WebhookURL:      qqWebhookURL(),
		InstalledAt:     row.InstalledAt.Time.UTC().Format(time.RFC3339),
		CreatedAt:       row.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:       row.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
}

// qqWebhookURL is the callback URL the operator must configure in the QQ bot
// console. MULTICA_QQ_WEBHOOK_URL wins so deployments behind a dedicated
// callback host can override it; otherwise use the API host.
func qqWebhookURL() string {
	if value := strings.TrimRight(strings.TrimSpace(os.Getenv("MULTICA_QQ_WEBHOOK_URL")), "/"); value != "" {
		return value
	}
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("MULTICA_PUBLIC_URL")), "/")
	if base == "" {
		base = resolveFrontendAppURL()
	}
	if base == "" {
		return ""
	}
	return base + "/api/webhooks/qq"
}

// ListQQInstallations (GET /api/workspaces/{id}/qq/installations) is
// member-visible so the Channels panel renders for non-admins.
func (h *Handler) ListQQInstallations(w http.ResponseWriter, r *http.Request) {
	if h.QQInstall == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"installations":     []QQInstallationResponse{},
			"configured":        false,
			"install_supported": false,
		})
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return
	}
	rows, err := h.QQInstall.ListByWorkspace(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list qq installations")
		return
	}
	out := make([]QQInstallationResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, qqInstallationToResponse(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"installations":     out,
		"configured":        true,
		"install_supported": true,
	})
}

type RegisterQQBotRequest struct {
	AppID     string `json:"app_id"`
	AppSecret string `json:"app_secret"`
	BotName   string `json:"bot_name,omitempty"`
}

// HandleQQWebhook is the public callback entry point. Configuring the at-rest
// key is what enables it; without a handler the integration is off.
func (h *Handler) HandleQQWebhook(w http.ResponseWriter, r *http.Request) {
	if h.QQWebhook == nil {
		writeFeatureDisabled(w, "qq_not_configured", "qq integration not enabled")
		return
	}
	h.QQWebhook.ServeHTTP(w, r)
}

// BeginQQScan (POST /api/workspaces/{id}/qq/scan?agent_id=…) creates a
// QR binding task against the QQ portal. Admin-only at the router: completing
// it installs a bot, exactly like the manual AppID/AppSecret form.
func (h *Handler) BeginQQScan(w http.ResponseWriter, r *http.Request) {
	if h.QQScan == nil {
		writeFeatureDisabled(w, "qq_not_configured", "qq integration not enabled")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return
	}
	agentIDStr := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if agentIDStr == "" {
		writeError(w, http.StatusBadRequest, "agent_id is required")
		return
	}
	agentUUID, ok := parseUUIDOrBadRequest(w, agentIDStr, "agent_id")
	if !ok {
		return
	}
	if _, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          agentUUID,
		WorkspaceID: wsUUID,
	}); err != nil {
		writeError(w, http.StatusNotFound, "agent not found in this workspace")
		return
	}
	initiatorUUID, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	view, err := h.QQScan.Begin(r.Context(), wsUUID, agentUUID, initiatorUUID)
	if err != nil {
		if errors.Is(err, qq.ErrScanUnavailable) {
			writeError(w, http.StatusBadGateway, "could not start QQ scan binding — check the server network and try again")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not start QQ scan binding")
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// PollQQScan (GET /api/workspaces/{id}/qq/scan/{sessionId}) returns the current
// bind status. The first completed poll installs the scanned credentials and
// publishes the same installation event as the manual form.
func (h *Handler) PollQQScan(w http.ResponseWriter, r *http.Request) {
	if h.QQScan == nil {
		writeFeatureDisabled(w, "qq_not_configured", "qq integration not enabled")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return
	}
	agentIDStr := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if agentIDStr == "" {
		writeError(w, http.StatusBadRequest, "agent_id is required")
		return
	}
	agentUUID, ok := parseUUIDOrBadRequest(w, agentIDStr, "agent_id")
	if !ok {
		return
	}
	initiatorUUID, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	sessionID := strings.TrimSpace(chi.URLParam(r, "sessionId"))
	if sessionID == "" {
		writeError(w, http.StatusBadRequest, "session id is required")
		return
	}
	view, err := h.QQScan.Poll(r.Context(), sessionID, wsUUID, agentUUID, initiatorUUID)
	if err != nil {
		if errors.Is(err, qq.ErrScanSessionNotFound) {
			writeError(w, http.StatusNotFound, "QQ scan session not found; generate a new code")
			return
		}
		if errors.Is(err, qq.ErrScanUnavailable) {
			writeError(w, http.StatusBadGateway, "QQ scan service is unavailable; try again shortly")
			return
		}
		writeError(w, http.StatusInternalServerError, "could not read QQ scan status")
		return
	}
	if view.NewInstallation {
		h.publish(protocol.EventQQInstallationCreated, uuidToString(wsUUID), "user", userID, map[string]any{
			"id": view.InstallationID,
		})
	}
	if view.Status == "success" {
		view.WebhookURL = qqWebhookURL()
	}
	writeJSON(w, http.StatusOK, view)
}

// RegisterQQBot (POST /api/workspaces/{id}/qq/install?agent_id=…) installs a
// QQ official bot for an agent. Admin-only at the router.
func (h *Handler) RegisterQQBot(w http.ResponseWriter, r *http.Request) {
	if h.QQInstall == nil {
		writeFeatureDisabled(w, "qq_not_configured", "qq integration not enabled")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return
	}
	agentIDStr := strings.TrimSpace(r.URL.Query().Get("agent_id"))
	if agentIDStr == "" {
		writeError(w, http.StatusBadRequest, "agent_id is required")
		return
	}
	agentUUID, ok := parseUUIDOrBadRequest(w, agentIDStr, "agent_id")
	if !ok {
		return
	}
	if _, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          agentUUID,
		WorkspaceID: wsUUID,
	}); err != nil {
		writeError(w, http.StatusNotFound, "agent not found in this workspace")
		return
	}
	initiatorUUID, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	var body RegisterQQBotRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	row, err := h.QQInstall.Register(r.Context(), qq.RegisterParams{
		WorkspaceID: wsUUID,
		AgentID:     agentUUID,
		InitiatorID: initiatorUUID,
		AppID:       body.AppID,
		AppSecret:   body.AppSecret,
		BotName:     body.BotName,
	})
	if err != nil {
		switch {
		case errors.Is(err, qq.ErrInvalidCredentials):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, qq.ErrCredentialsRejected):
			writeError(w, http.StatusBadRequest, "QQ rejected this AppID and AppSecret — copy them again from the bot's development settings")
		case errors.Is(err, qq.ErrCredentialsUnverifiable):
			writeError(w, http.StatusServiceUnavailable, "could not reach the QQ bot platform to verify these credentials — check the server network and try again; nothing was saved")
		case errors.Is(err, qq.ErrBotOwnedBySameWorkspace):
			writeError(w, http.StatusConflict, "this QQ bot is already connected to another agent in this workspace — disconnect it there first")
		case errors.Is(err, qq.ErrBotOwnedByArchivedAgent):
			writeError(w, http.StatusConflict, "this QQ bot is connected to an archived agent in this workspace — restore that agent, or disconnect its bot, before connecting it here")
		case errors.Is(err, qq.ErrBotOwnedByAnotherWorkspace):
			writeError(w, http.StatusConflict, "this QQ bot is already connected to a different Multica workspace — disconnect it there first")
		default:
			writeError(w, http.StatusInternalServerError, "could not save this QQ bot — the credentials were not saved")
		}
		return
	}
	h.publish(protocol.EventQQInstallationCreated, uuidToString(row.WorkspaceID), "user", userID, map[string]any{
		"id": uuidToString(row.ID),
	})
	writeJSON(w, http.StatusOK, qqInstallationToResponse(row))
}

// RevokeQQInstallation (DELETE /api/workspaces/{id}/qq/installations/{installationId})
// flips status to 'revoked'. Admin-only at the router.
func (h *Handler) RevokeQQInstallation(w http.ResponseWriter, r *http.Request) {
	if h.QQInstall == nil {
		writeFeatureDisabled(w, "qq_not_configured", "qq integration not configured")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return
	}
	instUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "installationId"), "installation id")
	if !ok {
		return
	}
	if _, err := h.QQInstall.GetInWorkspace(r.Context(), instUUID, wsUUID); err != nil {
		if errors.Is(err, qq.ErrInstallationNotFound) {
			writeError(w, http.StatusNotFound, "qq installation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load installation")
		return
	}
	if err := h.QQInstall.Revoke(r.Context(), instUUID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke installation")
		return
	}
	h.publish(protocol.EventQQInstallationRevoked, uuidToString(wsUUID), "user", userID, map[string]any{
		"id": uuidToString(instUUID),
	})
	w.WriteHeader(http.StatusNoContent)
}

type RedeemQQBindingTokenRequest struct {
	Token string `json:"token"`
}

type RedeemQQBindingTokenResponse struct {
	WorkspaceID    string `json:"workspace_id"`
	InstallationID string `json:"installation_id"`
	QQUserID       string `json:"qq_user_id"`
}

// RedeemQQBindingToken (POST /api/qq/binding/redeem) binds the QQ openid the
// token carries to the logged-in Multica user. The redeemer's identity comes
// from the session, never from the token.
func (h *Handler) RedeemQQBindingToken(w http.ResponseWriter, r *http.Request) {
	if h.QQBindingTokens == nil {
		writeFeatureDisabled(w, "qq_not_configured", "qq integration not configured")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	var req RedeemQQBindingTokenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Token == "" {
		writeError(w, http.StatusBadRequest, "token is required")
		return
	}
	userUUID, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	redeemed, err := h.QQBindingTokens.RedeemAndBind(r.Context(), req.Token, userUUID)
	if err != nil {
		switch {
		case errors.Is(err, qq.ErrBindingTokenInvalid):
			writeError(w, http.StatusGone, "binding token invalid or expired")
		case errors.Is(err, qq.ErrBindingAlreadyAssigned):
			writeError(w, http.StatusConflict, "this QQ account is already bound to a different Multica user")
		case errors.Is(err, qq.ErrBindingNotWorkspaceMember):
			writeError(w, http.StatusForbidden, "binding refused (are you a workspace member?)")
		default:
			writeError(w, http.StatusInternalServerError, "failed to redeem token")
		}
		return
	}
	writeJSON(w, http.StatusOK, RedeemQQBindingTokenResponse{
		WorkspaceID:    uuidToString(redeemed.WorkspaceID),
		InstallationID: uuidToString(redeemed.InstallationID),
		QQUserID:       redeemed.QQUserID,
	})
}
