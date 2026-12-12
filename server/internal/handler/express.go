package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/integrations/express"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type expressInstallationResponse struct {
	ID              string `json:"id"`
	WorkspaceID     string `json:"workspace_id"`
	AgentID         string `json:"agent_id"`
	BotID           string `json:"bot_id"`
	BotUsername     string `json:"bot_username"`
	InstallerUserID string `json:"installer_user_id"`
	Status          string `json:"status"`
	InstalledAt     string `json:"installed_at"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
	ServerURL       string `json:"server_url"`
	WebhookURL      string `json:"webhook_url"`
}

func (h *Handler) expressInstallation(row db.ChannelInstallation) expressInstallationResponse {
	info := express.DecodePublicConfig(row.Config)
	return expressInstallationResponse{
		ID: uuidToString(row.ID), WorkspaceID: uuidToString(row.WorkspaceID), AgentID: uuidToString(row.AgentID),
		BotID: info.BotID, BotUsername: info.BotUsername, InstallerUserID: uuidToString(row.InstallerUserID), Status: row.Status,
		InstalledAt: row.InstalledAt.Time.UTC().Format(time.RFC3339),
		CreatedAt:   row.CreatedAt.Time.UTC().Format(time.RFC3339), UpdatedAt: row.UpdatedAt.Time.UTC().Format(time.RFC3339),
		ServerURL: info.ServerURL, WebhookURL: h.Express.WebhookURL(row.ID),
	}
}

func (h *Handler) ExpressListInstallations(w http.ResponseWriter, r *http.Request) {
	out := []expressInstallationResponse{}
	configured := h.Express != nil
	if configured {
		wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
		if !ok {
			return
		}
		rows, err := h.Express.List(r.Context(), wsID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list eXpress installations")
			return
		}
		for _, row := range rows {
			out = append(out, h.expressInstallation(row))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"installations": out, "configured": configured, "install_supported": configured})
}

func decodeExpressRequest(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	if dec.Decode(v) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func (h *Handler) ExpressInstall(w http.ResponseWriter, r *http.Request) {
	if h.Express == nil {
		writeError(w, http.StatusServiceUnavailable, "eXpress integration not configured")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	installer, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return
	}
	agent, ok := h.loadAgentForUser(w, r, r.URL.Query().Get("agent_id"))
	if !ok {
		return
	}
	if agent.WorkspaceID != wsID {
		writeError(w, http.StatusNotFound, "agent not found in this workspace")
		return
	}
	var body struct {
		BotID     string `json:"bot_id"`
		BotSecret string `json:"bot_secret"`
		ServerURL string `json:"server_url"`
	}
	if !decodeExpressRequest(w, r, &body) {
		return
	}
	row, err := h.Express.Install(r.Context(), express.RegisterParams{
		WorkspaceID: wsID, AgentID: agent.ID, InstallerID: installer, BotID: body.BotID, BotSecret: body.BotSecret, ServerURL: body.ServerURL,
	})
	if err != nil {
		switch {
		case errors.Is(err, express.ErrInvalidConfig), errors.Is(err, express.ErrRejectedCredentials):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, express.ErrNotAdmin):
			writeError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, express.ErrConflict):
			writeError(w, http.StatusConflict, err.Error())
		case errors.Is(err, express.ErrUnavailable):
			writeError(w, http.StatusBadGateway, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "failed to install eXpress bot")
		}
		return
	}
	writeJSON(w, http.StatusOK, h.expressInstallation(row))
}

func (h *Handler) ExpressDeleteInstallation(w http.ResponseWriter, r *http.Request) {
	if h.Express == nil {
		writeError(w, http.StatusServiceUnavailable, "eXpress integration not configured")
		return
	}
	wsID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace id")
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "installationId"), "installation id")
	if !ok {
		return
	}
	if err := h.Express.Revoke(r.Context(), wsID, id); err != nil {
		if errors.Is(err, express.ErrNotFound) {
			writeError(w, http.StatusNotFound, err.Error())
		} else {
			writeError(w, http.StatusInternalServerError, "failed to revoke eXpress installation")
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ExpressBind(w http.ResponseWriter, r *http.Request) {
	if h.Express == nil {
		writeError(w, http.StatusServiceUnavailable, "eXpress integration not configured")
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	user, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if !decodeExpressRequest(w, r, &body) {
		return
	}
	row, err := h.Express.Redeem(r.Context(), body.Token, user)
	if err != nil {
		switch {
		case errors.Is(err, express.ErrTokenInvalid):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, express.ErrNotMember):
			writeError(w, http.StatusForbidden, err.Error())
		case errors.Is(err, express.ErrAlreadyBound):
			writeError(w, http.StatusConflict, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, "failed to redeem eXpress binding token")
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status": "bound", "workspace_id": uuidToString(row.WorkspaceID), "installation_id": uuidToString(row.InstallationID),
	})
}

func (h *Handler) ExpressCommand(w http.ResponseWriter, r *http.Request) {
	if h.Express == nil {
		http.NotFound(w, r)
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "installationId"), "installation id")
	if ok {
		h.Express.Command(w, r, id)
	}
}

func (h *Handler) ExpressNotificationCallback(w http.ResponseWriter, r *http.Request) {
	if h.Express == nil {
		http.NotFound(w, r)
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "installationId"), "installation id")
	if ok {
		h.Express.NotificationCallback(w, r, id)
	}
}

func (h *Handler) ExpressStatus(w http.ResponseWriter, r *http.Request) {
	if h.Express == nil {
		http.NotFound(w, r)
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "installationId"), "installation id")
	if ok {
		h.Express.Status(w, r, id)
	}
}
