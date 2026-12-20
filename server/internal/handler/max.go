package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/integrations/max"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type maxInstallationResponse struct {
	ID              string `json:"id"`
	WorkspaceID     string `json:"workspace_id"`
	AgentID         string `json:"agent_id"`
	BotID           string `json:"bot_id"`
	BotUsername     string `json:"bot_username"`
	InstallerUserID string `json:"installer_user_id"`
	Status          string `json:"status"`
	WebhookURL      string `json:"webhook_url,omitempty"`
	InstalledAt     string `json:"installed_at"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

func maxInstallationToResponse(row db.ChannelInstallation) maxInstallationResponse {
	cfg := max.DecodePublicConfig(row.Config)
	status := row.Status
	if status == "active" && cfg.WebhookPending {
		status = "pending"
	}
	return maxInstallationResponse{
		ID: uuidToString(row.ID), WorkspaceID: uuidToString(row.WorkspaceID),
		AgentID: uuidToString(row.AgentID), InstallerUserID: uuidToString(row.InstallerUserID),
		BotID: cfg.BotID, BotUsername: cfg.BotUsername, Status: status, WebhookURL: cfg.WebhookURL,
		InstalledAt: row.InstalledAt.Time.UTC().Format(time.RFC3339),
		CreatedAt:   row.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:   row.UpdatedAt.Time.UTC().Format(time.RFC3339),
	}
}

func (h *Handler) ListMaxInstallations(w http.ResponseWriter, r *http.Request) {
	installations := []maxInstallationResponse{}
	configured := h.MaxInstall != nil
	if configured {
		workspaceID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
		if !ok {
			return
		}
		rows, err := h.MaxInstall.List(r.Context(), workspaceID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not list MAX installations")
			return
		}
		for _, row := range rows {
			installations = append(installations, maxInstallationToResponse(row))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"installations": installations, "configured": configured, "install_supported": configured})
}

func (h *Handler) RegisterMaxBot(w http.ResponseWriter, r *http.Request) {
	if h.MaxInstall == nil {
		writeMaxNotConfigured(w)
		return
	}
	user, ok := requireUserID(w, r)
	if !ok {
		return
	}
	actorID, ok := parseUUIDOrBadRequest(w, user, "user id")
	if !ok {
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return
	}
	agentID, ok := parseUUIDOrBadRequest(w, r.URL.Query().Get("agent_id"), "agent id")
	if !ok {
		return
	}
	var body struct {
		BotToken string `json:"bot_token"`
	}
	if err := decodeMaxJSON(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	row, err := h.MaxInstall.Register(r.Context(), max.RegisterParams{WorkspaceID: workspaceID, AgentID: agentID, InitiatorID: actorID, BotToken: body.BotToken})
	if err != nil {
		writeMaxInstallError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, maxInstallationToResponse(row))
}

func (h *Handler) RevokeMaxInstallation(w http.ResponseWriter, r *http.Request) {
	if h.MaxInstall == nil {
		writeMaxNotConfigured(w)
		return
	}
	user, ok := requireUserID(w, r)
	if !ok {
		return
	}
	actorID, ok := parseUUIDOrBadRequest(w, user, "user id")
	if !ok {
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return
	}
	installationID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "installationId"), "installation id")
	if !ok {
		return
	}
	if err := h.MaxInstall.Revoke(r.Context(), installationID, workspaceID, actorID); err != nil {
		writeMaxInstallError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) RedeemMaxBindingToken(w http.ResponseWriter, r *http.Request) {
	if h.MaxBindingTokens == nil {
		writeMaxNotConfigured(w)
		return
	}
	user, ok := requireUserID(w, r)
	if !ok {
		return
	}
	actorID, ok := parseUUIDOrBadRequest(w, user, "user id")
	if !ok {
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := decodeMaxJSON(w, r, &body); err != nil || body.Token == "" {
		writeError(w, http.StatusBadRequest, "binding token is required")
		return
	}
	result, err := h.MaxBindingTokens.RedeemAndBind(r.Context(), body.Token, actorID)
	switch {
	case errors.Is(err, max.ErrBindingTokenInvalid):
		writeError(w, http.StatusGone, "binding token invalid or expired")
	case errors.Is(err, max.ErrBindingAlreadyAssigned):
		writeError(w, http.StatusConflict, "this MAX account is linked to a different Multica user")
	case errors.Is(err, max.ErrBindingNotWorkspaceMember):
		writeError(w, http.StatusForbidden, "you must be a workspace member to link this MAX account")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not redeem the MAX binding token")
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"status": "bound", "workspace_id": uuidToString(result.WorkspaceID),
			"installation_id": uuidToString(result.InstallationID), "max_user_id": result.MaxUserID,
		})
	}
}

func (h *Handler) MaxWebhook(w http.ResponseWriter, r *http.Request) {
	if h.MaxChannel == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	installationID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "installationId"), "installation id")
	if !ok {
		return
	}
	h.MaxChannel.ServeWebhook(w, r, installationID)
}

func decodeMaxJSON(w http.ResponseWriter, r *http.Request, target any) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func writeMaxNotConfigured(w http.ResponseWriter) {
	writeFeatureDisabled(w, "max_not_configured", "MAX integration is unavailable")
}

func writeMaxInstallError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, max.ErrInvalidBotToken), errors.Is(err, max.ErrCredentialsRejected):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, max.ErrWebhookConfigured), errors.Is(err, max.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, max.ErrAccess):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, max.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, max.ErrProviderUnavailable):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "could not update the MAX installation")
	}
}
