package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/jira"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// ── Response shapes ─────────────────────────────────────────────────────────

// JiraConnectionResponse is the JSON shape for a stored Jira connection.
// Secrets are never included.
type JiraConnectionResponse struct {
	ID           string `json:"id"`
	WorkspaceID  string `json:"workspace_id"`
	BaseURL      string `json:"base_url"`
	AccountEmail string `json:"account_email"`
	// JQL filter used by Sync now. Empty means the default
	// `assignee = currentUser()` is applied at sync time.
	JQL       string `json:"jql"`
	CreatedAt string `json:"created_at"`
}

const defaultJiraSyncJQL = "assignee = currentUser()"
const jiraSyncMaxIssues = 100

// isJiraConfigured reports whether the at-rest encryption key is wired.
// Setting MULTICA_JIRA_SECRET_KEY is the operator's opt-in (same model as
// MULTICA_VCS_SECRET_KEY / channel secret keys).
func (h *Handler) isJiraConfigured() bool { return h.JiraSecretBox != nil }

func (h *Handler) jiraConnectionToResponse(c db.JiraConnection) JiraConnectionResponse {
	return JiraConnectionResponse{
		ID:           uuidToString(c.ID),
		WorkspaceID:  uuidToString(c.WorkspaceID),
		BaseURL:      c.BaseUrl,
		AccountEmail: c.AccountEmail,
		JQL:          c.Jql.String,
		CreatedAt:    timestampToString(c.CreatedAt),
	}
}

func (h *Handler) sealJiraSecret(plaintext string) (string, error) {
	sealed, err := h.JiraSecretBox.Seal([]byte(plaintext))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (h *Handler) openJiraSecret(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	ciphertext, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", err
	}
	plaintext, err := h.JiraSecretBox.Open(ciphertext)
	if err != nil {
		return "", err
	}
	return string(plaintext), nil
}

// ── Handlers ────────────────────────────────────────────────────────────────

// ListJiraConnections (GET /workspaces/{id}/jira/connections) is
// member-visible; connect/disconnect/sync are admin-gated by the router.
func (h *Handler) ListJiraConnections(w http.ResponseWriter, r *http.Request) {
	workspaceID := chi.URLParam(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	member, _ := middleware.MemberFromContext(r.Context())
	canManage := roleAllowed(member.Role, "owner", "admin")

	rows, err := h.Queries.ListJiraConnectionsByWorkspace(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list connections")
		return
	}
	out := make([]JiraConnectionResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, h.jiraConnectionToResponse(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connections": out,
		"configured":  h.isJiraConfigured(),
		"can_manage":  canManage,
	})
}

type connectJiraRequest struct {
	BaseURL      string `json:"base_url"`
	AccountEmail string `json:"account_email"`
	APIToken     string `json:"api_token"`
	JQL          string `json:"jql"`
}

// ConnectJira (POST /workspaces/{id}/jira/connections) validates the supplied
// site URL + email + API token against the live Jira site, stores the token
// encrypted, and returns the connection (no secrets).
func (h *Handler) ConnectJira(w http.ResponseWriter, r *http.Request) {
	workspaceID := chi.URLParam(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	if !h.isJiraConfigured() {
		writeError(w, http.StatusServiceUnavailable, "jira integration not configured (MULTICA_JIRA_SECRET_KEY unset)")
		return
	}

	var req connectJiraRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	baseURL := jira.NormalizeBaseURL(req.BaseURL)
	email := strings.TrimSpace(req.AccountEmail)
	token := strings.TrimSpace(req.APIToken)
	if baseURL == "" || email == "" || token == "" {
		writeError(w, http.StatusBadRequest, "base_url, account_email and api_token are required")
		return
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		writeError(w, http.StatusBadRequest, "base_url must be an absolute http(s) URL")
		return
	}

	if _, err := h.JiraClient.ValidateCredentials(r.Context(), baseURL, email, token); err != nil {
		if errors.Is(err, jira.ErrUnauthorized) {
			writeError(w, http.StatusBadRequest, "jira rejected the email/API token pair")
			return
		}
		writeError(w, http.StatusBadGateway, "could not reach the jira site")
		return
	}

	tokenEnc, err := h.sealJiraSecret(token)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encrypt token")
		return
	}

	var connectedBy pgtype.UUID
	if member, ok := middleware.MemberFromContext(r.Context()); ok {
		connectedBy = member.UserID
	}

	conn, err := h.Queries.UpsertJiraConnection(r.Context(), db.UpsertJiraConnectionParams{
		WorkspaceID:       wsUUID,
		BaseUrl:           baseURL,
		AccountEmail:      email,
		ApiTokenEncrypted: tokenEnc,
		ConnectedByID:     connectedBy,
		Jql:               ptrToText(strPtrOrNil(strings.TrimSpace(req.JQL))),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save connection")
		return
	}

	resp := h.jiraConnectionToResponse(conn)
	h.publish(protocol.EventJiraConnectionCreated, workspaceID, "system", "", map[string]any{"id": resp.ID})
	writeJSON(w, http.StatusOK, resp)
}

// JiraSyncResponse summarizes one pull-based sync run.
type JiraSyncResponse struct {
	Created int `json:"created"`
	Updated int `json:"updated"`
	Total   int `json:"total"`
}

// SyncJiraConnection (POST /workspaces/{id}/jira/connections/{connectionId}/sync)
// pulls issues from the Jira site via JQL search and mirrors them into Multica.
func (h *Handler) SyncJiraConnection(w http.ResponseWriter, r *http.Request) {
	workspaceID := chi.URLParam(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	connUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "connectionId"), "connection id")
	if !ok {
		return
	}
	if !h.isJiraConfigured() {
		writeError(w, http.StatusServiceUnavailable, "jira integration not configured (MULTICA_JIRA_SECRET_KEY unset)")
		return
	}
	conn, err := h.Queries.GetJiraConnectionByID(r.Context(), connUUID)
	if err != nil || uuidToString(conn.WorkspaceID) != uuidToString(wsUUID) {
		writeError(w, http.StatusNotFound, "jira connection not found")
		return
	}

	token, err := h.openJiraSecret(conn.ApiTokenEncrypted)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to decrypt api token")
		return
	}
	jql := strings.TrimSpace(conn.Jql.String)
	if jql == "" {
		jql = defaultJiraSyncJQL
	}

	issues, err := h.JiraClient.SearchIssues(r.Context(), conn.BaseUrl, conn.AccountEmail, token, jql, jiraSyncMaxIssues)
	if err != nil {
		switch {
		case errors.Is(err, jira.ErrUnauthorized):
			writeError(w, http.StatusBadRequest, "jira rejected the stored credentials; reconnect the site")
		case errors.Is(err, jira.ErrBadRequest):
			writeError(w, http.StatusBadRequest, "jira rejected the JQL query")
		default:
			writeError(w, http.StatusBadGateway, "could not reach the jira site")
		}
		return
	}

	var resp JiraSyncResponse
	resp.Total = len(issues)
	for _, issue := range issues {
		ev := jira.IssueEvent{
			IssueID:     issue.ID,
			IssueKey:    issue.Key,
			Summary:     issue.Summary,
			Description: issue.Description,
			Status:      issue.Status,
			Priority:    issue.Priority,
		}
		switch h.syncJiraIssue(r.Context(), conn, ev) {
		case jiraSyncCreated:
			resp.Created++
		case jiraSyncUpdated:
			resp.Updated++
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// GetJiraConnection (GET /workspaces/{id}/jira/connections/{connectionId}).
func (h *Handler) GetJiraConnection(w http.ResponseWriter, r *http.Request) {
	workspaceID := chi.URLParam(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	connUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "connectionId"), "connection id")
	if !ok {
		return
	}
	conn, err := h.Queries.GetJiraConnectionByID(r.Context(), connUUID)
	if err != nil || uuidToString(conn.WorkspaceID) != uuidToString(wsUUID) {
		writeError(w, http.StatusNotFound, "jira connection not found")
		return
	}
	writeJSON(w, http.StatusOK, h.jiraConnectionToResponse(conn))
}

// DeleteJiraConnection (DELETE /workspaces/{id}/jira/connections/{connectionId}).
func (h *Handler) DeleteJiraConnection(w http.ResponseWriter, r *http.Request) {
	workspaceID := chi.URLParam(r, "id")
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	idUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "connectionId"), "connection id")
	if !ok {
		return
	}
	if err := h.Queries.DeleteJiraConnection(r.Context(), db.DeleteJiraConnectionParams{
		ID:          idUUID,
		WorkspaceID: wsUUID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to remove connection")
		return
	}
	h.publish(protocol.EventJiraConnectionDeleted, workspaceID, "system", "", map[string]any{
		"id": chi.URLParam(r, "connectionId"),
	})
	w.WriteHeader(http.StatusNoContent)
}

type jiraSyncOutcome int

const (
	jiraSyncSkipped jiraSyncOutcome = iota
	jiraSyncCreated
	jiraSyncUpdated
)

// syncJiraIssue creates or syncs the Multica issue mirrored from a Jira issue
// and writes App metadata keys used by agents (jira.key / jira.url / jira.status).
func (h *Handler) syncJiraIssue(ctx context.Context, conn db.JiraConnection, ev jira.IssueEvent) jiraSyncOutcome {
	if ev.IssueKey == "" {
		slog.Warn("jira: issue event missing key")
		return jiraSyncSkipped
	}

	if ev.Summary == "" {
		token, err := h.openJiraSecret(conn.ApiTokenEncrypted)
		if err != nil {
			slog.Error("jira: decrypt api token failed", "err", err)
			return jiraSyncSkipped
		}
		issue, err := h.JiraClient.GetIssue(ctx, conn.BaseUrl, conn.AccountEmail, token, ev.IssueKey)
		if err != nil {
			slog.Warn("jira: enrich issue failed", "key", ev.IssueKey, "err", err)
			return jiraSyncSkipped
		}
		ev.Summary = issue.Summary
		if ev.Description == "" {
			ev.Description = issue.Description
		}
		if ev.IssueID == "" {
			ev.IssueID = issue.ID
		}
		if ev.Status == "" {
			ev.Status = issue.Status
		}
	}
	if ev.Summary == "" {
		slog.Warn("jira: issue has no summary after enrichment", "key", ev.IssueKey)
		return jiraSyncSkipped
	}

	workspaceID := uuidToString(conn.WorkspaceID)

	link, err := h.Queries.GetJiraIssueLink(ctx, db.GetJiraIssueLinkParams{
		ConnectionID: conn.ID,
		JiraIssueKey: ev.IssueKey,
	})
	switch {
	case err == nil:
		issue, err := h.Queries.SyncIssueFromJira(ctx, db.SyncIssueFromJiraParams{
			ID:          link.MulticaIssueID,
			Title:       ev.Summary,
			Description: ptrToText(strPtrOrNil(ev.Description)),
			WorkspaceID: conn.WorkspaceID,
		})
		if err != nil {
			slog.Warn("jira: sync mirrored issue failed", "key", ev.IssueKey, "err", err)
			h.touchJiraIssueLink(ctx, conn, ev, link.MulticaIssueID, "error")
			return jiraSyncSkipped
		}
		h.touchJiraIssueLink(ctx, conn, ev, issue.ID, "synced")
		h.writeJiraIssueMetadata(ctx, conn, issue.ID, ev)
		prefix := h.getIssuePrefix(ctx, conn.WorkspaceID)
		h.publish(protocol.EventIssueUpdated, workspaceID, "system", "", map[string]any{
			"issue": issueToResponse(issue, prefix),
		})
		return jiraSyncUpdated
	case errors.Is(err, pgx.ErrNoRows):
		if !conn.ConnectedByID.Valid {
			slog.Warn("jira: connection has no connected_by user; cannot create mirrored issue", "key", ev.IssueKey)
			return jiraSyncSkipped
		}
		res, err := h.IssueService.Create(ctx, service.IssueCreateParams{
			WorkspaceID:    conn.WorkspaceID,
			Title:          ev.Summary,
			Description:    ptrToText(strPtrOrNil(ev.Description)),
			Status:         "todo",
			Priority:       "none",
			CreatorType:    "member",
			CreatorID:      conn.ConnectedByID,
			OriginType:     strToText("jira"),
			OriginID:       conn.ID,
			AllowDuplicate: true,
		}, service.IssueCreateOpts{Platform: "jira"})
		if err != nil {
			slog.Warn("jira: create mirrored issue failed", "key", ev.IssueKey, "err", err)
			return jiraSyncSkipped
		}
		h.touchJiraIssueLink(ctx, conn, ev, res.Issue.ID, "synced")
		h.writeJiraIssueMetadata(ctx, conn, res.Issue.ID, ev)
		return jiraSyncCreated
	default:
		slog.Warn("jira: lookup issue link failed", "key", ev.IssueKey, "err", err)
		return jiraSyncSkipped
	}
}

func (h *Handler) touchJiraIssueLink(ctx context.Context, conn db.JiraConnection, ev jira.IssueEvent, multicaIssueID pgtype.UUID, status string) {
	if _, err := h.Queries.UpsertJiraIssueLink(ctx, db.UpsertJiraIssueLinkParams{
		WorkspaceID:    conn.WorkspaceID,
		ConnectionID:   conn.ID,
		JiraIssueKey:   ev.IssueKey,
		JiraIssueID:    ev.IssueID,
		MulticaIssueID: multicaIssueID,
		SyncStatus:     status,
	}); err != nil {
		slog.Warn("jira: upsert issue link failed", "key", ev.IssueKey, "err", err)
	}
}

func (h *Handler) writeJiraIssueMetadata(ctx context.Context, conn db.JiraConnection, issueID pgtype.UUID, ev jira.IssueEvent) {
	set := func(key, value string) {
		if value == "" {
			return
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return
		}
		if _, err := h.Queries.SetIssueMetadataKey(ctx, db.SetIssueMetadataKeyParams{
			ID:          issueID,
			WorkspaceID: conn.WorkspaceID,
			Key:         key,
			Value:       raw,
		}); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("jira: write metadata failed", "key", key, "issue_key", ev.IssueKey, "err", err)
		}
	}
	set("jira.key", ev.IssueKey)
	set("jira.url", jira.BrowseURL(conn.BaseUrl, ev.IssueKey))
	set("jira.status", ev.Status)
}
