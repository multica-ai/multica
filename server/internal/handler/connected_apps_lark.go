package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/integrations/composio"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Native Lark/Feishu CLI app handlers (MUL-11014).

// AppConnectionMetadata carries non-secret provider metadata (such as Feishu
// vs Lark brand, public App ID, account display name, and granted domains).
type AppConnectionMetadata struct {
	Brand          string   `json:"brand,omitempty"`
	AppID          string   `json:"app_id,omitempty"`
	AccountName    string   `json:"account_name,omitempty"`
	GrantedDomains []string `json:"granted_domains,omitempty"`
	GrantedScopes  []string `json:"granted_scopes,omitempty"`
}

func connectionFromLark(row db.LarkAppConnection) AppConnectionResponse {
	var scopes []string
	if strings.TrimSpace(row.GrantedScopes) != "" {
		scopes = strings.Fields(row.GrantedScopes)
	}
	conn := AppConnectionResponse{
		ID:          uuidToString(row.ID),
		ToolkitSlug: row.AppSlug,
		Status:      row.Status,
		ConnectedAt: timestampToString(row.ConnectedAt),
		LastUsedAt:  timestampToPtr(row.LastUsedAt),
		Metadata: &AppConnectionMetadata{
			Brand:          row.Brand,
			AppID:          row.AppID,
			AccountName:    row.AccountName,
			GrantedDomains: connectedapps.DomainsFromScopes(row.GrantedScopes),
			GrantedScopes:  scopes,
		},
	}
	if row.Scope == connectedapps.ScopeTeam {
		conn.ConnectedBy = uuidToPtr(row.ConnectedBy)
	}
	return conn
}

func (h *Handler) larkConnections(r *http.Request, scope string, workspaceID, owner pgtype.UUID) ([]db.LarkAppConnection, error) {
	if h.ConnectedApps == nil || !h.ConnectedApps.LarkAppEnabled() {
		return nil, nil
	}
	return h.Queries.ListLarkAppConnectionsForOwner(r.Context(), db.ListLarkAppConnectionsForOwnerParams{
		Scope: scope, OwnerID: owner, WorkspaceID: workspaceID,
	})
}

func (h *Handler) larkPersonalConnection(ctx context.Context, id, userID pgtype.UUID) (db.LarkAppConnection, error) {
	if h.ConnectedApps == nil || !h.ConnectedApps.LarkAppEnabled() {
		return db.LarkAppConnection{}, pgx.ErrNoRows
	}
	return h.Queries.GetLarkAppConnectionForOwner(ctx, db.GetLarkAppConnectionForOwnerParams{
		ID: id, Scope: connectedapps.ScopePersonal, OwnerID: userID,
	})
}

// AppsLarkProxy (POST /api/apps/lark/proxy) is the server-side proxy called by
// the daemon's task-scoped Lark auth sidecar. Authenticated by task run token.
func (h *Handler) AppsLarkProxy(w http.ResponseWriter, r *http.Request) {
	if h.ConnectedApps == nil || !h.composioMCPAppsEnabled(r.Context()) {
		http.Error(w, "connected apps are not configured", http.StatusServiceUnavailable)
		return
	}
	h.ConnectedApps.ServeLarkProxy(w, r)
}

// ListLarkAppDomains (GET /api/apps/lark/domains) lists the selectable business
// domains and the caller's existing Lark app registration (if any) so the UI
// can skip Step 2a on reconnect or incremental scope changes.
func (h *Handler) ListLarkAppDomains(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	if !h.ConnectedApps.LarkAppEnabled() {
		writeFeatureDisabled(w, "apps_not_configured", "Feishu / Lark app is not configured")
		return
	}
	var existing map[string]any
	if row, err := h.Queries.GetLarkAppConnectionForScope(r.Context(), db.GetLarkAppConnectionForScopeParams{
		AppSlug:     connectedapps.LarkAppSlug,
		Scope:       connectedapps.ScopePersonal,
		OwnerID:     member.UserID,
		WorkspaceID: workspaceID,
	}); err == nil && row.Status != "revoked" && row.AppID != "" && len(row.AppSecret) > 0 {
		existing = map[string]any{
			"app_id":          row.AppID,
			"brand":           row.Brand,
			"status":          row.Status,
			"account_name":    row.AccountName,
			"granted_domains": connectedapps.DomainsFromScopes(row.GrantedScopes),
			"granted_scopes":  strings.Fields(row.GrantedScopes),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"domains":      connectedapps.LarkDomainPresets,
		"existing_app": existing,
	})
}

// BeginLarkAppRegister (POST /api/apps/lark/register/begin) initiates Step 2a
// (RFC 8628 PersonalAgent QR creation).
func (h *Handler) BeginLarkAppRegister(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	if !h.ConnectedApps.Catalog(r.Context(), workspaceID).Allows(connectedapps.LarkAppSlug) {
		writeError(w, http.StatusForbidden, "Feishu / Lark is not enabled in this workspace")
		return
	}
	var req struct {
		Scope string `json:"scope"`
		Brand string `json:"brand"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, http.ErrBodyReadAfterClose) {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Scope == "" {
		req.Scope = connectedapps.ScopePersonal
	}
	res, err := h.ConnectedApps.BeginLarkRegister(r.Context(), req.Scope, workspaceID, member.UserID, member.UserID, req.Brand)
	if err != nil {
		writeLarkConnectError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// PollLarkAppRegister (POST /api/apps/lark/register/poll) polls Step 2a.
func (h *Handler) PollLarkAppRegister(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	var req struct {
		Scope        string `json:"scope"`
		SessionToken string `json:"session_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Scope == "" {
		req.Scope = connectedapps.ScopePersonal
	}
	res, err := h.ConnectedApps.PollLarkRegister(r.Context(), req.Scope, workspaceID, member.UserID, member.UserID, req.SessionToken)
	if err != nil {
		writeLarkConnectError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// SaveLarkManualApp (POST /api/apps/lark/manual-app) saves manually entered
// enterprise self-built app credentials before Device Flow OAuth login.
func (h *Handler) SaveLarkManualApp(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	if !h.ConnectedApps.Catalog(r.Context(), workspaceID).Allows(connectedapps.LarkAppSlug) {
		writeError(w, http.StatusForbidden, "Feishu / Lark is not enabled in this workspace")
		return
	}
	var req struct {
		Scope     string `json:"scope"`
		Brand     string `json:"brand"`
		AppID     string `json:"app_id"`
		AppSecret string `json:"app_secret"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Scope == "" {
		req.Scope = connectedapps.ScopePersonal
	}
	row, err := h.ConnectedApps.SaveLarkManualApp(r.Context(), req.Scope, workspaceID, member.UserID, member.UserID, req.Brand, req.AppID, req.AppSecret)
	if err != nil {
		writeLarkConnectError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ready",
		"app_id": row.AppID,
		"brand":  row.Brand,
	})
}

// BeginLarkAppAuth (POST /api/apps/lark/auth/begin) initiates Step 2b (OAuth
// Device Flow login & scope selection).
func (h *Handler) BeginLarkAppAuth(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	var req struct {
		Scope         string   `json:"scope"`
		Domains       []string `json:"domains"`
		Scopes        []string `json:"scopes"`
		ReplaceScopes bool     `json:"replace_scopes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, http.ErrBodyReadAfterClose) {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Scope == "" {
		req.Scope = connectedapps.ScopePersonal
	}
	res, err := h.ConnectedApps.BeginLarkAuth(r.Context(), req.Scope, workspaceID, member.UserID, member.UserID, req.Domains, req.Scopes, req.ReplaceScopes)
	if err != nil {
		writeLarkConnectError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// PollLarkAppAuth (POST /api/apps/lark/auth/poll) polls Step 2b and activates
// the connection on success.
func (h *Handler) PollLarkAppAuth(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	var req struct {
		Scope        string `json:"scope"`
		SessionToken string `json:"session_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Scope == "" {
		req.Scope = connectedapps.ScopePersonal
	}
	res, err := h.ConnectedApps.PollLarkAuth(r.Context(), req.Scope, workspaceID, member.UserID, member.UserID, req.SessionToken)
	if err != nil {
		writeLarkConnectError(w, r, err)
		return
	}
	out := map[string]any{
		"status": res.Status,
	}
	if res.Interval > 0 {
		out["interval"] = res.Interval
	}
	if res.Message != "" {
		out["message"] = res.Message
	}
	if res.Connection != nil {
		out["connection"] = connectionFromLark(*res.Connection)
	}
	if res.Status == "connected" {
		h.nudgeLarkCLIWarmupForUser(r.Context(), workspaceID, member.UserID)
	}
	writeJSON(w, http.StatusOK, out)
}

func writeLarkConnectError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, composio.ErrToolkitNotSupported):
		writeFeatureDisabled(w, "apps_not_configured", "Feishu / Lark app is not configured")
	case errors.Is(err, connectedapps.ErrLarkScopeUnsupported):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, connectedapps.ErrLarkSessionInvalid):
		writeError(w, http.StatusBadRequest, "connect session expired or invalid; please start again")
	case errors.Is(err, connectedapps.ErrLarkAppNotConfigured):
		writeError(w, http.StatusPreconditionFailed, "please create or configure a Feishu / Lark app first")
	default:
		slog.Warn("lark app connect failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusBadGateway, err.Error())
	}
}
