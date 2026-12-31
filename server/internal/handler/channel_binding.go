package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/dingtalk"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A person's own chat-account links, shared by every platform: what a binding
// link would link, which accounts are linked, and unlinking one. Creating the
// link stays with each platform's redeem endpoint.

// channelBindingBodyLimit bounds the preview body; a token is 43 characters.
const channelBindingBodyLimit = 4 << 10

const channelAccountNoticeTimeout = 30 * time.Second

const channelBindingSessionOnlyMessage = "linked chat accounts can only be managed from a signed-in session"

// PreviewChannelBindingRequest is the body of a preview. ChannelType is the
// stored platform key ("feishu", "slack").
type PreviewChannelBindingRequest struct {
	ChannelType string `json:"channel_type"`
	Token       string `json:"token"`
}

// ChannelBindingPreviewResponse is what the bind page shows before the user
// confirms. ChannelUserName is empty when the platform gave no name.
type ChannelBindingPreviewResponse struct {
	ChannelType     string `json:"channel_type"`
	ChannelUserID   string `json:"channel_user_id"`
	ChannelUserName string `json:"channel_user_name"`
	WorkspaceName   string `json:"workspace_name"`
	AgentName       string `json:"agent_name"`
}

// MyChannelBindingResponse is one chat account linked to the caller. AgentName
// is empty when the bot's agent no longer exists.
type MyChannelBindingResponse struct {
	ID              string `json:"id"`
	WorkspaceID     string `json:"workspace_id"`
	WorkspaceName   string `json:"workspace_name"`
	ChannelType     string `json:"channel_type"`
	ChannelUserID   string `json:"channel_user_id"`
	ChannelUserName string `json:"channel_user_name"`
	AgentName       string `json:"agent_name"`
	BoundAt         string `json:"bound_at"`
}

// requireChannelBindingSession admits only a person signed in through a
// session. A personal access token sits in a file on a machine, so it may not
// inspect or change which chat accounts act as its owner.
func requireChannelBindingSession(w http.ResponseWriter, r *http.Request) (pgtype.UUID, bool) {
	if isMachineCredentialActor(r) || middleware.IsPersonalAccessToken(r.Context()) {
		writeError(w, http.StatusForbidden, channelBindingSessionOnlyMessage)
		return pgtype.UUID{}, false
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return pgtype.UUID{}, false
	}
	return parseUUIDOrBadRequest(w, userID, "user id")
}

// PreviewChannelBinding (POST /api/channel-binding/preview) describes a binding
// link to the signed-in user without using it up. It refuses with the statuses
// and messages of the redeem endpoints, and names nothing the caller could not
// see after redeeming.
func (h *Handler) PreviewChannelBinding(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireChannelBindingSession(w, r)
	if !ok {
		return
	}
	var req PreviewChannelBindingRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, channelBindingBodyLimit)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Token == "" {
		writeError(w, http.StatusBadRequest, "token is required")
		return
	}

	// Every platform stores the hex SHA-256 of the raw token.
	hash := sha256.Sum256([]byte(req.Token))
	preview, err := h.Queries.PreviewChannelBindingToken(r.Context(), db.PreviewChannelBindingTokenParams{
		TokenHash:   hex.EncodeToString(hash[:]),
		ChannelType: req.ChannelType,
	})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusGone, "binding token invalid or expired")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load binding link")
		return
	}
	if _, err := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      userID,
		WorkspaceID: preview.WorkspaceID,
	}); err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusForbidden, "binding refused (are you a workspace member?)")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load binding link")
		return
	}
	existing, err := h.Queries.GetChannelUserBindingByUserID(r.Context(), db.GetChannelUserBindingByUserIDParams{
		InstallationID: preview.InstallationID,
		ChannelUserID:  preview.ChannelUserID,
	})
	if err != nil && !isNotFound(err) {
		writeError(w, http.StatusInternalServerError, "failed to load binding link")
		return
	}
	if err == nil && existing.MulticaUserID != userID {
		writeError(w, http.StatusConflict, "this chat account is already bound to a different Multica user")
		return
	}
	writeJSON(w, http.StatusOK, ChannelBindingPreviewResponse{
		ChannelType:     req.ChannelType,
		ChannelUserID:   preview.ChannelUserID,
		ChannelUserName: preview.ChannelUserName,
		WorkspaceName:   preview.WorkspaceName,
		AgentName:       preview.AgentName,
	})
}

// ListMyChannelBindings (GET /api/me/channel-bindings) lists the chat accounts
// linked to the signed-in user, across workspaces.
func (h *Handler) ListMyChannelBindings(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireChannelBindingSession(w, r)
	if !ok {
		return
	}
	rows, err := h.Queries.ListChannelUserBindingsForUser(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list linked chat accounts")
		return
	}
	bindings := make([]MyChannelBindingResponse, 0, len(rows))
	for _, row := range rows {
		bindings = append(bindings, MyChannelBindingResponse{
			ID:              uuidToString(row.ID),
			WorkspaceID:     uuidToString(row.WorkspaceID),
			WorkspaceName:   row.WorkspaceName,
			ChannelType:     row.ChannelType,
			ChannelUserID:   row.ChannelUserID,
			ChannelUserName: row.ChannelUserName,
			AgentName:       row.AgentName,
			BoundAt:         timestampToString(row.BoundAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"bindings": bindings})
}

// DeleteMyChannelBinding (DELETE /api/me/channel-bindings/{bindingId}) unlinks
// one of the signed-in user's chat accounts. Someone else's binding answers
// like one that does not exist.
func (h *Handler) DeleteMyChannelBinding(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireChannelBindingSession(w, r)
	if !ok {
		return
	}
	bindingID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "bindingId"), "binding id")
	if !ok {
		return
	}
	removed, err := h.Queries.UnlinkChannelUserBinding(r.Context(), db.UnlinkChannelUserBindingParams{
		ID:            bindingID,
		MulticaUserID: userID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to unlink chat account")
		return
	}
	if len(removed) == 0 {
		writeError(w, http.StatusNotFound, "linked chat account not found")
		return
	}
	for _, binding := range removed {
		// The DingTalk bot list carries the viewer's own linked ids.
		if binding.ChannelType == string(dingtalk.TypeDingTalk) {
			h.publish(protocol.EventDingTalkAccountBindingUpdated, uuidToString(binding.WorkspaceID), "user", uuidToString(userID), map[string]any{
				"id": uuidToString(binding.InstallationID),
			})
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// notifyChannelAccountLinked emails the user that a chat account was just
// linked to them. It runs after the response is decided and only logs a
// failure: the link exists either way.
func (h *Handler) notifyChannelAccountLinked(ctx context.Context, userID, installationID pgtype.UUID, channelUserID string) {
	if h.EmailService == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	go func() {
		ctx, cancel := context.WithTimeout(ctx, channelAccountNoticeTimeout)
		defer cancel()
		if err := h.sendChannelAccountLinkedEmail(ctx, userID, installationID, channelUserID); err != nil {
			slog.WarnContext(ctx, "failed to send chat account linked notice",
				"user_id", uuidToString(userID), "installation_id", uuidToString(installationID), "error", err)
		}
	}()
}

func (h *Handler) sendChannelAccountLinkedEmail(ctx context.Context, userID, installationID pgtype.UUID, channelUserID string) error {
	binding, err := h.Queries.GetChannelUserBindingByUserID(ctx, db.GetChannelUserBindingByUserIDParams{
		InstallationID: installationID,
		ChannelUserID:  channelUserID,
	})
	if err != nil {
		return err
	}
	user, err := h.Queries.GetUser(ctx, userID)
	if err != nil {
		return err
	}
	workspace, err := h.Queries.GetWorkspace(ctx, binding.WorkspaceID)
	if err != nil {
		return err
	}
	var config struct {
		DisplayName string `json:"display_name"`
	}
	// The name is optional; the account id is always shown.
	_ = json.Unmarshal(binding.Config, &config)
	settingsURL := ""
	if base := strings.TrimRight(h.cfg.AppURL, "/"); base != "" {
		settingsURL = base + "/" + url.PathEscape(workspace.Slug) + "/settings?tab=profile&section=linked-chat-accounts"
	}
	return h.EmailService.SendChannelAccountLinkedEmail(service.ChannelAccountLinkedEmail{
		To:            user.Email,
		Language:      user.Language.String,
		Platform:      binding.ChannelType,
		AccountID:     binding.ChannelUserID,
		AccountName:   config.DisplayName,
		WorkspaceName: workspace.Name,
		At:            binding.BoundAt.Time,
		SettingsURL:   settingsURL,
	})
}
