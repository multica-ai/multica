package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/integrations/composio"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Connected Apps v2 (MUL-8516). Team accounts belong to the workspace and are
// managed by admins; personal accounts belong to a member. Agents get apps
// with an account scope and a level; every call goes through the gateway in
// internal/connectedapps.

// AppConnectionResponse is one team or personal account.
type AppConnectionResponse struct {
	ID             string                 `json:"id"`
	ToolkitSlug    string                 `json:"toolkit_slug"`
	Status         string                 `json:"status"`
	ConnectedBy    *string                `json:"connected_by,omitempty"`
	ConnectedAt    string                 `json:"connected_at"`
	LastUsedAt     *string                `json:"last_used_at"`
	ActionsBlocked bool                   `json:"actions_blocked"`
	Metadata       *AppConnectionMetadata `json:"metadata,omitempty"`
}

// AgentAppResponse is one app attached to an agent.
type AgentAppResponse struct {
	AgentID      string `json:"agent_id"`
	ToolkitSlug  string `json:"toolkit_slug"`
	AccountScope string `json:"account_scope"`
	Level        string `json:"level"`
}

// AppTeamRequestResponse is one app members asked the admins to connect a
// team account for.
type AppTeamRequestResponse struct {
	ToolkitSlug string `json:"toolkit_slug"`
	// RequestedBy lists everyone waiting, oldest first: whoever started each
	// waiting run, and members who asked.
	RequestedBy []string `json:"requested_by"`
	// AskedBy is the members who asked themselves, which they can withdraw.
	AskedBy         []string `json:"asked_by"`
	AgentIDs        []string `json:"agent_ids"`
	LastRequestedAt string   `json:"last_requested_at"`
}

// AppsOverviewResponse backs Settings › Apps.
type AppsOverviewResponse struct {
	CatalogMode     string                   `json:"catalog_mode"`
	AllowedToolkits []string                 `json:"allowed_toolkits"`
	CanManage       bool                     `json:"can_manage"`
	Team            []AppConnectionResponse  `json:"team"`
	Personal        []AppConnectionResponse  `json:"personal"`
	AgentApps       []AgentAppResponse       `json:"agent_apps"`
	TeamRequests    []AppTeamRequestResponse `json:"team_requests"`
}

// AppCatalogEntry is one app in the add-app dialog.
type AppCatalogEntry struct {
	Slug             string `json:"slug"`
	Name             string `json:"name"`
	Logo             string `json:"logo,omitempty"`
	Category         string `json:"category,omitempty"`
	CategoryID       string `json:"category_id,omitempty"`
	Curated          bool   `json:"curated"`
	RecommendedScope string `json:"recommended_scope,omitempty"`
	// ConnectMethod is "oauth" or "key" (the member enters an API key or
	// token); empty for apps that are not Composio toolkits.
	ConnectMethod string `json:"connect_method,omitempty"`
	// Provider identifies non-Composio backends ("multica_remote", "multica_cli").
	Provider string `json:"provider,omitempty"`
	// Allowed is false only in the admin's full view (?view=all) for apps
	// the workspace catalog leaves out.
	Allowed bool `json:"allowed"`
}

// AppToolResponse is one tool of an app with how it is classified.
type AppToolResponse struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	AutoClass   string `json:"auto_class"`
	Class       string `json:"class"`
	Overridden  bool   `json:"overridden"`
}

// IssueAppCallResponse is one call an issue's runs made. Errors stay with
// the account owner, like an account's activity.
type IssueAppCallResponse struct {
	ID                 string  `json:"id"`
	TaskID             *string `json:"task_id"`
	AgentID            string  `json:"agent_id"`
	AccountScope       string  `json:"account_scope"`
	AccountOwnerUserID *string `json:"account_owner_user_id"`
	ToolkitSlug        string  `json:"toolkit_slug"`
	ToolSlug           string  `json:"tool_slug"`
	ActionClass        string  `json:"action_class"`
	Outcome            string  `json:"outcome"`
	RequestID          *string `json:"request_id"`
	Error              *string `json:"error"`
	CreatedAt          string  `json:"created_at"`
}

// AppRuleResponse is the policy of one action class for one account.
type AppRuleResponse struct {
	ActionClass   string `json:"action_class"`
	Policy        string `json:"policy"`
	DefaultPolicy string `json:"default_policy"`
	Custom        bool   `json:"custom"`
}

// AppToolCallResponse is one row of an app's activity.
type AppToolCallResponse struct {
	ID            string  `json:"id"`
	AgentID       string  `json:"agent_id"`
	IssueID       *string `json:"issue_id"`
	ChatSessionID *string `json:"chat_session_id"`
	TriggeredBy   *string `json:"triggered_by"`
	ToolSlug      string  `json:"tool_slug"`
	ActionClass   string  `json:"action_class"`
	Outcome       string  `json:"outcome"`
	Error         *string `json:"error"`
	CreatedAt     string  `json:"created_at"`
}

// AppRequestResponse is one confirmation or connection request. Arguments and
// results are shown only to the approver: a personal account's draft email is
// not for everyone who can open the issue. AddsApp marks a pending connection
// request whose approval also adds the app to the agent.
type AppRequestResponse struct {
	ID                string          `json:"id"`
	Kind              string          `json:"kind"`
	Status            string          `json:"status"`
	AgentID           string          `json:"agent_id"`
	IssueID           *string         `json:"issue_id"`
	ChatSessionID     *string         `json:"chat_session_id"`
	ApproverUserID    string          `json:"approver_user_id"`
	AccountScope      string          `json:"account_scope"`
	ToolkitSlug       string          `json:"toolkit_slug"`
	ToolSlug          string          `json:"tool_slug"`
	ActionClass       string          `json:"action_class"`
	Summary           string          `json:"summary"`
	Arguments         json.RawMessage `json:"arguments,omitempty"`
	ApprovedArguments json.RawMessage `json:"approved_arguments,omitempty"`
	Result            json.RawMessage `json:"result,omitempty"`
	Error             *string         `json:"error"`
	Reason            *string         `json:"reason"`
	Redacted          bool            `json:"redacted"`
	AddsApp           bool            `json:"adds_app"`
	// CanDecide is whether the viewer may answer the request: any admin for a
	// team account request, otherwise its approver. The member waiting on a
	// team account request can still withdraw it.
	CanDecide bool    `json:"can_decide"`
	ExpiresAt string  `json:"expires_at"`
	DecidedBy *string `json:"decided_by"`
	DecidedAt *string `json:"decided_at"`
	CreatedAt string  `json:"created_at"`
}

func (h *Handler) appsReady(w http.ResponseWriter, r *http.Request) bool {
	if h.ConnectedApps == nil || !h.composioMCPAppsEnabled(r.Context()) {
		writeFeatureDisabled(w, "apps_not_configured", "connected apps are not configured")
		return false
	}
	return true
}

func (h *Handler) requireAppProvider(w http.ResponseWriter, slug string) bool {
	if !h.ConnectedApps.AppConfigured(slug) {
		writeFeatureDisabled(w, "apps_not_configured", connectedapps.AppLabel(slug)+" is not configured on this server")
		return false
	}
	return true
}

// appsMember returns the caller's membership and whether they administer the
// workspace. Every Connected Apps endpoint behind it is for people: a run's
// credential acts as its owner, and must not approve its own calls, change
// the owner's rules, or read the owner's requests and accounts. Runs reach
// apps only through the gateway.
func (h *Handler) appsMember(w http.ResponseWriter, r *http.Request) (db.Member, pgtype.UUID, bool, bool) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, humanActorOnlyMessage)
		return db.Member{}, pgtype.UUID{}, false, false
	}
	workspaceID := ctxWorkspaceID(r.Context())
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return db.Member{}, pgtype.UUID{}, false, false
	}
	return member, parseUUID(workspaceID), roleAllowed(member.Role, "owner", "admin"), true
}

func connectionFromTeam(row db.WorkspaceComposioConnection) AppConnectionResponse {
	return AppConnectionResponse{
		ID:          uuidToString(row.ID),
		ToolkitSlug: row.ToolkitSlug,
		Status:      row.Status,
		ConnectedBy: uuidToPtr(row.ConnectedBy),
		ConnectedAt: timestampToString(row.ConnectedAt),
		LastUsedAt:  timestampToPtr(row.LastUsedAt),
	}
}

func connectionFromPersonal(row db.UserComposioConnection) AppConnectionResponse {
	return AppConnectionResponse{
		ID:          uuidToString(row.ID),
		ToolkitSlug: row.ToolkitSlug,
		Status:      row.Status,
		ConnectedAt: timestampToString(row.ConnectedAt),
		LastUsedAt:  timestampToPtr(row.LastUsedAt),
	}
}

func agentAppResponse(row db.AgentApp) AgentAppResponse {
	return AgentAppResponse{
		AgentID:      uuidToString(row.AgentID),
		ToolkitSlug:  row.ToolkitSlug,
		AccountScope: row.AccountScope,
		Level:        row.Level,
	}
}

// GetAppsOverview (GET /api/apps) returns the workspace's team accounts, the
// caller's personal accounts, and which agents use which apps.
func (h *Handler) GetAppsOverview(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var team []db.WorkspaceComposioConnection
	var personal []db.UserComposioConnection
	if h.Composio != nil {
		var err error
		team, err = h.Queries.ListWorkspaceComposioConnections(ctx, workspaceID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list team accounts")
			return
		}
		personal, err = h.Queries.ListUserComposioConnectionsAnyStatus(ctx, db.ListUserComposioConnectionsAnyStatusParams{UserID: member.UserID, WorkspaceID: workspaceID})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list personal accounts")
			return
		}
	}
	remoteTeam, err := h.remoteConnections(r, connectedapps.ScopeTeam, workspaceID, workspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list team accounts")
		return
	}
	remotePersonal, err := h.remoteConnections(r, connectedapps.ScopePersonal, workspaceID, member.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list personal accounts")
		return
	}
	larkPersonal, err := h.larkConnections(r, connectedapps.ScopePersonal, workspaceID, member.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list personal accounts")
		return
	}
	agentApps, err := h.Queries.ListAgentAppsInWorkspace(ctx, workspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agent apps")
		return
	}
	teamRequests, err := h.Queries.ListTeamAccountRequestSummaries(ctx, workspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list team account requests")
		return
	}
	teamRows := make([]AppConnectionResponse, 0, len(team)+len(remoteTeam))
	for _, row := range team {
		teamRows = append(teamRows, connectionFromTeam(row))
	}
	for _, row := range remoteTeam {
		teamRows = append(teamRows, connectionFromRemote(row))
	}
	personalRows := make([]AppConnectionResponse, 0, len(personal)+len(remotePersonal)+len(larkPersonal))
	for _, row := range personal {
		personalRows = append(personalRows, connectionFromPersonal(row))
	}
	for _, row := range remotePersonal {
		personalRows = append(personalRows, connectionFromRemote(row))
	}
	for _, row := range larkPersonal {
		personalRows = append(personalRows, connectionFromLark(row))
	}
	slugs := make([]string, 0, len(teamRows)+len(personalRows))
	for _, row := range teamRows {
		slugs = append(slugs, row.ToolkitSlug)
	}
	for _, row := range personalRows {
		slugs = append(slugs, row.ToolkitSlug)
	}
	rules, err := h.Queries.ListAppActionRulesForRun(ctx, db.ListAppActionRulesForRunParams{
		WorkspaceID: workspaceID, ToolkitSlugs: slugs, OwnerUserID: member.UserID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load account access")
		return
	}
	blocked := map[string]bool{}
	for _, rule := range rules {
		if rule.Policy == connectedapps.PolicyBlock {
			blocked[uuidToString(rule.OwnerUserID)+":"+rule.ToolkitSlug] = true
		}
	}
	catalog := h.ConnectedApps.Catalog(ctx, workspaceID)
	resp := AppsOverviewResponse{
		CatalogMode:     catalog.Mode,
		AllowedToolkits: append([]string{}, catalog.Allowed...),
		CanManage:       isAdmin,
		Team:            make([]AppConnectionResponse, 0, len(teamRows)),
		Personal:        make([]AppConnectionResponse, 0, len(personalRows)),
		AgentApps:       make([]AgentAppResponse, 0, len(agentApps)),
		TeamRequests:    make([]AppTeamRequestResponse, 0, len(teamRequests)),
	}
	activeTeam := map[string]bool{}
	for _, connection := range teamRows {
		connection.ActionsBlocked = blocked[uuidToString(pgtype.UUID{})+":"+connection.ToolkitSlug]
		resp.Team = append(resp.Team, connection)
		if connection.Status == "active" {
			activeTeam[connectedapps.NormalizeSlug(connection.ToolkitSlug)] = true
		}
	}
	for _, row := range teamRequests {
		if activeTeam[row.ToolkitSlug] {
			continue
		}
		resp.TeamRequests = append(resp.TeamRequests, AppTeamRequestResponse{
			ToolkitSlug:     row.ToolkitSlug,
			RequestedBy:     uniqueStrings(uuidStringsOrEmpty(row.RequestedBy)),
			AskedBy:         uniqueStrings(uuidStringsOrEmpty(row.AskedBy)),
			AgentIDs:        uniqueStrings(uuidStringsOrEmpty(row.AgentIds)),
			LastRequestedAt: timestampToString(row.LastRequestedAt),
		})
	}
	for _, connection := range personalRows {
		connection.ActionsBlocked = blocked[uuidToString(member.UserID)+":"+connection.ToolkitSlug]
		resp.Personal = append(resp.Personal, connection)
	}
	// Clients replace the full app list on save. Keep unavailable bindings
	// here so editing another app cannot silently drop them.
	for _, row := range agentApps {
		resp.AgentApps = append(resp.AgentApps, agentAppResponse(row))
	}
	writeJSON(w, http.StatusOK, resp)
}

// uniqueStrings drops repeats, keeping the first of each.
func uniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, v := range in {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// ListAppCatalog (GET /api/apps/catalog) is every app the workspace may add.
// An admin passing ?view=all gets every connectable app, each marked with
// whether the catalog allows it, to edit a custom list.
func (h *Handler) ListAppCatalog(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	_, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	viewAll := isAdmin && r.URL.Query().Get("view") == "all"
	var toolkits []composio.ToolkitView
	if h.Composio != nil {
		var err error
		toolkits, err = h.Composio.ListToolkits(r.Context())
		if err != nil {
			slog.Warn("apps catalog failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusBadGateway, "failed to load apps")
			return
		}
	}
	catalog := h.ConnectedApps.Catalog(r.Context(), workspaceID)
	remoteApps := h.ConnectedApps.RemoteApps()
	cliApps := h.ConnectedApps.CLIApps()
	out := make([]AppCatalogEntry, 0, len(remoteApps)+len(cliApps)+len(toolkits))
	for _, app := range remoteApps {
		allowed := catalog.Allows(app.Slug)
		if !allowed && !viewAll {
			continue
		}
		entry := AppCatalogEntry{Slug: app.Slug, Name: app.Name, Category: app.Category, Provider: connectedapps.RemoteProvider, Allowed: allowed}
		if curated, ok := connectedapps.Curated(app.Slug); ok {
			entry.Curated, entry.RecommendedScope = true, curated.Scope
		}
		out = append(out, entry)
	}
	for _, app := range cliApps {
		allowed := catalog.Allows(app.Slug)
		if !allowed && !viewAll {
			continue
		}
		entry := AppCatalogEntry{Slug: app.Slug, Name: app.Name, Category: app.Category, Provider: connectedapps.CLIProvider, Allowed: allowed}
		if curated, ok := connectedapps.Curated(app.Slug); ok {
			entry.Curated, entry.RecommendedScope = true, curated.Scope
		}
		out = append(out, entry)
	}
	for _, tk := range toolkits {
		slug := connectedapps.NormalizeSlug(tk.Slug)
		if _, remote := h.ConnectedApps.RemoteApp(slug); remote {
			continue
		}
		if h.ConnectedApps.IsCLIApp(slug) {
			continue
		}
		allowed := catalog.Allows(slug)
		if !allowed && !viewAll {
			continue
		}
		entry := AppCatalogEntry{
			Slug: slug, Name: tk.Name, Logo: tk.LogoURL, Category: tk.Category, CategoryID: tk.CategoryID,
			ConnectMethod: tk.ConnectMethod, Allowed: allowed,
		}
		if app, ok := connectedapps.Curated(slug); ok {
			entry.Curated, entry.RecommendedScope = true, app.Scope
		}
		out = append(out, entry)
	}
	// Curated apps first, each group keeping Composio's usage order.
	sort.SliceStable(out, func(i, j int) bool { return out[i].Curated && !out[j].Curated })
	writeJSON(w, http.StatusOK, map[string]any{"catalog_mode": catalog.Mode, "apps": out})
}

type appSlugRequest struct {
	ToolkitSlug string `json:"toolkit_slug"`
	// ReturnTo is the app path to come back to after the hosted flow.
	ReturnTo string `json:"return_to"`
	// Desktop is true when the flow started from the Desktop app and opened
	// in the system browser, so the callback returns to Desktop instead of
	// redirecting into the web app.
	Desktop bool `json:"desktop,omitempty"`
}

func (h *Handler) decodeAppSlug(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID) (appSlugRequest, bool) {
	var req appSlugRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return req, false
	}
	slug := connectedapps.NormalizeSlug(req.ToolkitSlug)
	if slug == "" {
		writeError(w, http.StatusBadRequest, "toolkit_slug is required")
		return req, false
	}
	if !h.ConnectedApps.Catalog(r.Context(), workspaceID).Allows(slug) {
		writeError(w, http.StatusForbidden, "this workspace does not allow this app")
		return req, false
	}
	req.ToolkitSlug = slug
	return req, h.requireAppProvider(w, slug)
}

func writeConnectError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, composio.ErrToolkitNotSupported) {
		writeError(w, http.StatusBadRequest, "app not supported")
		return
	}
	slog.Warn("apps connect failed", append(logger.RequestAttrs(r), "error", err)...)
	writeError(w, http.StatusBadGateway, "failed to start connect")
}

// ConnectTeamApp (POST /api/apps/team/connect) starts connecting the
// workspace's team account for an app. Admins only.
func (h *Handler) ConnectTeamApp(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	if !isAdmin {
		writeError(w, http.StatusForbidden, "only workspace admins can connect team accounts")
		return
	}
	req, ok := h.decodeAppSlug(w, r, workspaceID)
	if !ok {
		return
	}
	if h.ConnectedApps.IsCLIApp(req.ToolkitSlug) {
		writeError(w, http.StatusBadRequest, connectedapps.ErrLarkScopeUnsupported.Error())
		return
	}
	// Reauthorizing the app's existing team account is always allowed. A new
	// one is an addition; an observed one is recorded by the callback once
	// the account is written (TeamAppConnectGate), so only rejections are
	// recorded here.
	if feature := h.paidFeature(r.Context(), workspaceID, entitlement.FeatureTeamAppAccounts); feature.active {
		reconnect, err := h.teamAppHasAccount(r.Context(), workspaceID, req.ToolkitSlug)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list team accounts")
			return
		}
		if !reconnect {
			if _, ok := feature.addition(r.Context(), teamAppOpConnect); !ok {
				writeFeatureLocked(w, entitlement.FeatureTeamAppAccounts)
				return
			}
		}
	}
	var url string
	var err error
	if _, remote := h.ConnectedApps.RemoteApp(req.ToolkitSlug); remote {
		url, err = h.ConnectedApps.BeginRemoteConnect(r.Context(), req.ToolkitSlug, connectedapps.ScopeTeam, workspaceID, workspaceID, member.UserID, req.ReturnTo, req.Desktop)
	} else {
		url, err = h.Composio.BeginTeamConnect(r.Context(), workspaceID, member.UserID, req.ToolkitSlug, req.ReturnTo, req.Desktop)
	}
	if err != nil {
		writeConnectError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ComposioConnectInitResponse{RedirectURL: url})
}

// ConnectPersonalApp (POST /api/apps/personal/connect) starts connecting the
// caller's own account, within the workspace's catalog.
func (h *Handler) ConnectPersonalApp(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	req, ok := h.decodeAppSlug(w, r, workspaceID)
	if !ok {
		return
	}
	if h.ConnectedApps.IsCLIApp(req.ToolkitSlug) {
		// Older desktop/web clients without the native Feishu / Lark device
		// flow call this endpoint and display the error string verbatim.
		writeErrorCode(w, http.StatusBadRequest, "client_update_required",
			connectedapps.AppLabel(req.ToolkitSlug)+" requires a newer Multica client to connect. Update your app and try again.")
		return
	}
	var url string
	var err error
	if _, remote := h.ConnectedApps.RemoteApp(req.ToolkitSlug); remote {
		url, err = h.ConnectedApps.BeginRemoteConnect(r.Context(), req.ToolkitSlug, connectedapps.ScopePersonal, workspaceID, member.UserID, member.UserID, req.ReturnTo, req.Desktop)
	} else {
		url, err = h.Composio.BeginConnectReturning(r.Context(), member.UserID, workspaceID, req.ToolkitSlug, req.ReturnTo, req.Desktop)
	}
	if err != nil {
		writeConnectError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ComposioConnectInitResponse{RedirectURL: url})
}

// DisconnectTeamApp (DELETE /api/apps/team/connections/{id}) revokes a team
// account and cancels the requests waiting on it. Admins only.
func (h *Handler) DisconnectTeamApp(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	_, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	if !isAdmin {
		writeError(w, http.StatusForbidden, "only workspace admins can disconnect team accounts")
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "connection id")
	if !ok {
		return
	}
	if h.Composio == nil {
		writeFeatureDisabled(w, "apps_not_configured", "team apps are not configured")
		return
	}
	slug := ""
	row, err := h.Composio.DisconnectTeam(r.Context(), workspaceID, id)
	if errors.Is(err, composio.ErrConnectionNotFound) {
		var remoteRow db.RemoteAppConnection
		remoteRow, err = h.ConnectedApps.DisconnectRemote(r.Context(), id, connectedapps.ScopeTeam, workspaceID)
		slug = remoteRow.AppSlug
	} else {
		slug = row.ToolkitSlug
	}
	if errors.Is(err, composio.ErrConnectionNotFound) {
		writeError(w, http.StatusNotFound, "connection not found")
		return
	}
	if err != nil {
		slog.Warn("apps team disconnect failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusBadGateway, "failed to disconnect")
		return
	}
	h.ConnectedApps.CancelTeamRequests(r.Context(), workspaceID, slug)
	w.WriteHeader(http.StatusNoContent)
}

// GetTeamAppImpact (GET /api/apps/team/impact?toolkit_slug=) is what
// disconnecting a team account would stop: the live agents that act as it.
// Admins only.
func (h *Handler) GetTeamAppImpact(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	_, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	if !isAdmin {
		writeError(w, http.StatusForbidden, "insufficient permissions")
		return
	}
	slug := connectedapps.NormalizeSlug(r.URL.Query().Get("toolkit_slug"))
	ctx := r.Context()
	apps, err := h.Queries.ListAgentAppsInWorkspace(ctx, workspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agent apps")
		return
	}
	agentIDs := []pgtype.UUID{}
	agents := []map[string]string{}
	for _, app := range apps {
		if app.ToolkitSlug != slug || app.AccountScope != connectedapps.ScopeTeam {
			continue
		}
		agent, err := h.Queries.GetAgent(ctx, app.AgentID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load agents")
			return
		}
		if agent.ArchivedAt.Valid {
			continue
		}
		agentIDs = append(agentIDs, app.AgentID)
		agents = append(agents, map[string]string{"id": uuidToString(app.AgentID), "name": agent.Name})
	}
	var tasks, autopilots int64
	if len(agentIDs) > 0 {
		tasks, _ = h.Queries.CountActiveTasksForAgents(ctx, agentIDs)
		autopilots, _ = h.Queries.CountActiveAutopilotsForAgents(ctx, db.CountActiveAutopilotsForAgentsParams{WorkspaceID: workspaceID, AgentIds: agentIDs})
	}
	pending, _ := h.Queries.CountPendingTeamAppActionRequests(ctx, db.CountPendingTeamAppActionRequestsParams{WorkspaceID: workspaceID, ToolkitSlug: slug})
	writeJSON(w, http.StatusOK, map[string]any{
		"agents":            agents,
		"active_tasks":      tasks,
		"active_autopilots": autopilots,
		"pending_requests":  pending,
	})
}

// RequestTeamApp (POST /api/apps/team/requests) asks the workspace's admins
// to connect a team account for an app. Asking again refreshes the ask
// without notifying the admins again.
func (h *Handler) RequestTeamApp(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	var req struct {
		ToolkitSlug string `json:"toolkit_slug"`
		AgentID     string `json:"agent_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	slug := connectedapps.NormalizeSlug(req.ToolkitSlug)
	if slug == "" {
		writeError(w, http.StatusBadRequest, "toolkit_slug is required")
		return
	}
	ctx := r.Context()
	if !h.ConnectedApps.Catalog(ctx, workspaceID).Allows(slug) {
		writeError(w, http.StatusForbidden, "this workspace does not allow this app")
		return
	}
	if !h.requireAppProvider(w, slug) {
		return
	}
	if h.ConnectedApps.IsCLIApp(slug) {
		writeError(w, http.StatusBadRequest, connectedapps.ErrLarkScopeUnsupported.Error())
		return
	}
	var agentID pgtype.UUID
	if req.AgentID != "" {
		id, ok := parseUUIDOrBadRequest(w, req.AgentID, "agent_id")
		if !ok {
			return
		}
		agent, err := h.Queries.GetAgent(ctx, id)
		if err != nil || agent.WorkspaceID != workspaceID || agent.ArchivedAt.Valid {
			writeError(w, http.StatusBadRequest, "agent not found")
			return
		}
		agentID = agent.ID
	}
	team, err := h.Queries.ListWorkspaceComposioConnections(ctx, workspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list team accounts")
		return
	}
	for _, row := range team {
		if row.Status == "active" && connectedapps.NormalizeSlug(row.ToolkitSlug) == slug {
			writeError(w, http.StatusConflict, "the workspace already has a team account for this app")
			return
		}
	}
	remoteTeam, err := h.remoteConnections(r, connectedapps.ScopeTeam, workspaceID, workspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list team accounts")
		return
	}
	for _, row := range remoteTeam {
		if row.Status == "active" && row.AppSlug == slug {
			writeError(w, http.StatusConflict, "the workspace already has a team account for this app")
			return
		}
	}
	if _, err := h.ConnectedApps.AskTeamAccount(ctx, workspaceID, member.UserID, slug, agentID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save the request")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DismissTeamAppRequests (DELETE /api/apps/team/requests?toolkit_slug=).
// An admin declines everything waiting for an app's team account: agents
// resume without it and members who asked are told. A member withdraws
// their own ask.
func (h *Handler) DismissTeamAppRequests(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	slug := connectedapps.NormalizeSlug(r.URL.Query().Get("toolkit_slug"))
	if slug == "" {
		writeError(w, http.StatusBadRequest, "toolkit_slug is required")
		return
	}
	if !isAdmin {
		if err := h.ConnectedApps.WithdrawTeamAsk(r.Context(), workspaceID, member.UserID, slug); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to withdraw the request")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := h.ConnectedApps.DeclineTeamConnectRequests(r.Context(), workspaceID, member.UserID, slug); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to decline the requests")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// maxAllowedToolkits bounds a custom catalog.
const maxAllowedToolkits = 500

// UpdateAppSettings (PUT /api/apps/settings) sets the catalog: all apps,
// curated ones, or a custom list. Admins only.
func (h *Handler) UpdateAppSettings(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	if !isAdmin {
		writeError(w, http.StatusForbidden, "insufficient permissions")
		return
	}
	var req struct {
		CatalogMode     string   `json:"catalog_mode"`
		AllowedToolkits []string `json:"allowed_toolkits"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	switch req.CatalogMode {
	case connectedapps.CatalogAll, connectedapps.CatalogCurated, connectedapps.CatalogCustom:
	default:
		writeError(w, http.StatusBadRequest, "catalog_mode must be all, curated or custom")
		return
	}
	allowed := []string{}
	seen := map[string]bool{}
	for _, raw := range req.AllowedToolkits {
		slug := connectedapps.NormalizeSlug(raw)
		if slug == "" || seen[slug] {
			continue
		}
		seen[slug] = true
		allowed = append(allowed, slug)
	}
	if len(allowed) > maxAllowedToolkits {
		writeError(w, http.StatusBadRequest, "too many apps in the list")
		return
	}
	row, err := h.Queries.UpsertWorkspaceAppSetting(r.Context(), db.UpsertWorkspaceAppSettingParams{
		WorkspaceID: workspaceID, CatalogMode: req.CatalogMode, AllowedToolkits: allowed, UpdatedBy: member.UserID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save settings")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"catalog_mode": row.CatalogMode, "allowed_toolkits": row.AllowedToolkits})
}

// ruleScope resolves whose rules a request reads or writes: the team account
// (owner NULL) or the caller's personal account.
func ruleScope(r *http.Request, member db.Member) (string, pgtype.UUID, bool) {
	switch r.URL.Query().Get("scope") {
	case connectedapps.ScopeTeam:
		return connectedapps.ScopeTeam, pgtype.UUID{}, true
	case connectedapps.ScopePersonal:
		return connectedapps.ScopePersonal, member.UserID, true
	}
	return "", pgtype.UUID{}, false
}

func (h *Handler) rulesResponse(ctx context.Context, workspaceID pgtype.UUID, slug string, owner pgtype.UUID) ([]AppRuleResponse, error) {
	rows, err := h.Queries.ListAppActionRules(ctx, db.ListAppActionRulesParams{WorkspaceID: workspaceID, ToolkitSlug: slug, OwnerUserID: owner})
	if err != nil {
		return nil, err
	}
	set := map[string]string{}
	for _, row := range rows {
		set[row.ActionClass] = row.Policy
	}
	out := make([]AppRuleResponse, 0, len(connectedapps.Classes))
	for _, class := range connectedapps.Classes {
		def := connectedapps.DefaultPolicy(slug, class)
		policy, custom := set[class]
		if !custom {
			policy = def
		}
		out = append(out, AppRuleResponse{ActionClass: class, Policy: policy, DefaultPolicy: def, Custom: custom})
	}
	return out, nil
}

// GetAppRules (GET /api/apps/rules?toolkit_slug=&scope=team|personal).
func (h *Handler) GetAppRules(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	_, owner, ok := ruleScope(r, member)
	if !ok {
		writeError(w, http.StatusBadRequest, "scope must be team or personal")
		return
	}
	slug := connectedapps.NormalizeSlug(r.URL.Query().Get("toolkit_slug"))
	rules, err := h.rulesResponse(r.Context(), workspaceID, slug, owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list rules")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

// UpdateAppRules (PUT /api/apps/rules?toolkit_slug=&scope=) replaces the
// rules of one account. Team rules need an admin; personal rules are the
// caller's own.
func (h *Handler) UpdateAppRules(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	scope, owner, ok := ruleScope(r, member)
	if !ok {
		writeError(w, http.StatusBadRequest, "scope must be team or personal")
		return
	}
	if scope == connectedapps.ScopeTeam && !isAdmin {
		writeError(w, http.StatusForbidden, "only workspace admins can change team account rules")
		return
	}
	slug := connectedapps.NormalizeSlug(r.URL.Query().Get("toolkit_slug"))
	if slug == "" {
		writeError(w, http.StatusBadRequest, "toolkit_slug is required")
		return
	}
	if !h.requireAppProvider(w, slug) {
		return
	}
	var req struct {
		Rules []appRuleInput `json:"rules"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	for _, rule := range req.Rules {
		if !connectedapps.ValidClass(rule.ActionClass) || !connectedapps.ValidPolicy(rule.Policy) {
			writeError(w, http.StatusBadRequest, "invalid rule")
			return
		}
	}
	// Custom team rules are part of team_app_accounts; personal rules are not.
	var admission featureAdmission
	if scope == connectedapps.ScopeTeam {
		if feature := h.paidFeature(r.Context(), workspaceID, entitlement.FeatureTeamAppAccounts); feature.active {
			rows, err := h.Queries.ListAppActionRules(r.Context(), db.ListAppActionRulesParams{WorkspaceID: workspaceID, ToolkitSlug: slug, OwnerUserID: owner})
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to list rules")
				return
			}
			current := make(map[string]string, len(rows))
			for _, row := range rows {
				current[row.ActionClass] = row.Policy
			}
			if teamRulesAdd(slug, current, req.Rules) {
				if admission, ok = feature.addition(r.Context(), teamAppOpChangeRules); !ok {
					writeFeatureLocked(w, entitlement.FeatureTeamAppAccounts)
					return
				}
			}
		}
	}
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save rules")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)
	for _, rule := range req.Rules {
		if _, err := qtx.UpsertAppActionRule(r.Context(), db.UpsertAppActionRuleParams{
			WorkspaceID: workspaceID, OwnerUserID: owner, ToolkitSlug: slug,
			ActionClass: rule.ActionClass, Policy: rule.Policy, UpdatedBy: member.UserID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save rules")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save rules")
		return
	}
	admission.admitted(r.Context())
	rules, err := h.rulesResponse(r.Context(), workspaceID, slug, owner)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list rules")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules})
}

// ListAppActivity (GET /api/apps/activity?toolkit_slug=&scope=) lists recent
// calls through one account. Team activity is for admins; personal activity
// for its owner.
func (h *Handler) ListAppActivity(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	scope, owner, ok := ruleScope(r, member)
	if !ok {
		writeError(w, http.StatusBadRequest, "scope must be team or personal")
		return
	}
	slug := connectedapps.NormalizeSlug(r.URL.Query().Get("toolkit_slug"))
	limit := int32(50)
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 200 {
		limit = int32(v)
	}
	var rows []db.AppToolCall
	var err error
	if scope == connectedapps.ScopeTeam {
		if !isAdmin {
			writeError(w, http.StatusForbidden, "insufficient permissions")
			return
		}
		rows, err = h.Queries.ListTeamAppToolCalls(r.Context(), db.ListTeamAppToolCallsParams{WorkspaceID: workspaceID, ToolkitSlug: slug, Limit: limit})
	} else {
		rows, err = h.Queries.ListPersonalAppToolCalls(r.Context(), db.ListPersonalAppToolCallsParams{WorkspaceID: workspaceID, ToolkitSlug: slug, AccountOwnerUserID: owner, Limit: limit})
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list activity")
		return
	}
	out := make([]AppToolCallResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, AppToolCallResponse{
			ID: uuidToString(row.ID), AgentID: uuidToString(row.AgentID),
			IssueID: uuidToPtr(row.IssueID), ChatSessionID: uuidToPtr(row.ChatSessionID), TriggeredBy: uuidToPtr(row.TriggeredBy),
			ToolSlug: row.ToolSlug, ActionClass: row.ActionClass, Outcome: row.Outcome,
			Error: textToPtr(row.Error), CreatedAt: timestampToString(row.CreatedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"calls": out})
}

// ListAppTools (GET /api/apps/tools?toolkit_slug=) lists an app's tools and
// how each is classified in this workspace.
func (h *Handler) ListAppTools(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	slug := connectedapps.NormalizeSlug(r.URL.Query().Get("toolkit_slug"))
	if slug == "" {
		writeError(w, http.StatusBadRequest, "toolkit_slug is required")
		return
	}
	if !h.requireAppProvider(w, slug) {
		return
	}
	if _, remote := h.ConnectedApps.RemoteApp(slug); remote {
		h.listRemoteAppTools(w, r, workspaceID, member.UserID, slug)
		return
	}
	if h.ConnectedApps.IsCLIApp(slug) {
		writeJSON(w, http.StatusOK, map[string]any{"tools": []AppToolResponse{}})
		return
	}
	tools, err := h.Composio.ListToolkitTools(r.Context(), slug)
	if err != nil {
		slog.Warn("apps tools failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusBadGateway, "failed to load tools")
		return
	}
	overrides := h.ConnectedApps.ClassOverrides(r.Context(), workspaceID, slug)
	out := make([]AppToolResponse, 0, len(tools))
	for _, t := range tools {
		auto := connectedapps.Classify(slug, t.Slug, t.Tags)
		class, overridden := overrides[strings.ToUpper(t.Slug)]
		if !overridden {
			class = auto
		}
		out = append(out, AppToolResponse{
			Slug: t.Slug, Name: t.Name, Description: t.Description,
			AutoClass: auto, Class: class, Overridden: overridden,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"tools": out})
}

// UpdateAppToolClass (PUT /api/apps/tools/class) corrects how one tool is
// classified in this workspace; an empty class restores the automatic one.
// Admins only, since the class decides what every account's rules apply.
func (h *Handler) UpdateAppToolClass(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	if !isAdmin {
		writeError(w, http.StatusForbidden, "only workspace admins can change how tools are classified")
		return
	}
	var req struct {
		ToolkitSlug string `json:"toolkit_slug"`
		ToolSlug    string `json:"tool_slug"`
		ActionClass string `json:"action_class"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	slug := connectedapps.NormalizeSlug(req.ToolkitSlug)
	tool := strings.ToUpper(strings.TrimSpace(req.ToolSlug))
	if slug == "" || tool == "" {
		writeError(w, http.StatusBadRequest, "toolkit_slug and tool_slug are required")
		return
	}
	if !h.requireAppProvider(w, slug) {
		return
	}
	var err error
	if req.ActionClass == "" {
		err = h.Queries.DeleteAppToolClassOverride(r.Context(), db.DeleteAppToolClassOverrideParams{
			WorkspaceID: workspaceID, ToolkitSlug: slug, ToolSlug: tool,
		})
	} else {
		if !connectedapps.ValidClass(req.ActionClass) {
			writeError(w, http.StatusBadRequest, "invalid action_class")
			return
		}
		err = h.Queries.UpsertAppToolClassOverride(r.Context(), db.UpsertAppToolClassOverrideParams{
			WorkspaceID: workspaceID, ToolkitSlug: slug, ToolSlug: tool,
			ActionClass: req.ActionClass, UpdatedBy: member.UserID,
		})
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListIssueAppCalls (GET /api/app-calls?issue_id=) lists the app calls an
// issue's runs made, for the call chips and the issue sidebar.
func (h *Handler) ListIssueAppCalls(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, _, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	issue, ok := h.loadIssueForUser(w, r, r.URL.Query().Get("issue_id"))
	if !ok {
		return
	}
	rows, err := h.Queries.ListIssueAppToolCalls(r.Context(), db.ListIssueAppToolCallsParams{WorkspaceID: workspaceID, IssueID: issue.ID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list calls")
		return
	}
	out := make([]IssueAppCallResponse, 0, len(rows))
	for _, row := range rows {
		call := IssueAppCallResponse{
			ID: uuidToString(row.ID), TaskID: uuidToPtr(row.TaskID), AgentID: uuidToString(row.AgentID),
			AccountScope: row.AccountScope, AccountOwnerUserID: uuidToPtr(row.AccountOwnerUserID),
			ToolkitSlug: row.ToolkitSlug, ToolSlug: row.ToolSlug, ActionClass: row.ActionClass,
			Outcome: row.Outcome, RequestID: uuidToPtr(row.RequestID), CreatedAt: timestampToString(row.CreatedAt),
		}
		if row.AccountOwnerUserID == member.UserID {
			call.Error = textToPtr(row.Error)
		}
		out = append(out, call)
	}
	writeJSON(w, http.StatusOK, map[string]any{"calls": out})
}

// ListAgentApps (GET /api/agents/{id}/apps).
func (h *Handler) ListAgentApps(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	rows, err := h.Queries.ListAgentApps(r.Context(), agent.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agent apps")
		return
	}
	out := make([]AgentAppResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, agentAppResponse(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"apps": out})
}

// UpdateAgentApps (PUT /api/agents/{id}/apps) replaces an agent's apps. The
// agent's manager may attach personal-account apps; team-account apps act as
// the whole workspace, so adding or changing one needs an admin.
func (h *Handler) UpdateAgentApps(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !h.canManageAgent(w, r, agent) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	var req struct {
		Apps []struct {
			ToolkitSlug  string `json:"toolkit_slug"`
			AccountScope string `json:"account_scope"`
			Level        string `json:"level"`
		} `json:"apps"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ctx := r.Context()
	existing, err := h.Queries.ListAgentApps(ctx, agent.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list agent apps")
		return
	}
	current := map[string]db.AgentApp{}
	for _, row := range existing {
		current[row.ToolkitSlug] = row
	}
	catalog := h.ConnectedApps.Catalog(ctx, workspaceID)
	keep := []string{}
	seen := map[string]bool{}
	type want struct{ slug, scope, level string }
	var wants []want
	teamAddition := ""
	for _, app := range req.Apps {
		if app.Level == "" {
			app.Level = connectedapps.DefaultLevel(agent.PermissionMode)
		}
		slug := connectedapps.NormalizeSlug(app.ToolkitSlug)
		if slug == "" || seen[slug] || !connectedapps.ValidScope(app.AccountScope) || !connectedapps.ValidLevel(app.Level) {
			writeError(w, http.StatusBadRequest, "invalid app")
			return
		}
		if connectedapps.IsBuiltinCLIApp(slug) && app.AccountScope == connectedapps.ScopeTeam {
			writeError(w, http.StatusBadRequest, connectedapps.ErrLarkScopeUnsupported.Error())
			return
		}
		seen[slug] = true
		prev, had := current[slug]
		changed := !had || prev.AccountScope != app.AccountScope || prev.Level != app.Level
		if changed && !catalog.Allows(slug) {
			writeError(w, http.StatusForbidden, "this workspace does not allow this app")
			return
		}
		if changed && !h.requireAppProvider(w, slug) {
			return
		}
		touchesTeam := app.AccountScope == connectedapps.ScopeTeam || (had && prev.AccountScope == connectedapps.ScopeTeam)
		if changed && touchesTeam && !isAdmin {
			writeError(w, http.StatusForbidden, "only workspace admins can give agents a team account")
			return
		}
		if op := agentTeamAppAdds(prev, had, app.AccountScope, app.Level); op != "" && teamAddition == "" {
			teamAddition = op
		}
		keep = append(keep, slug)
		wants = append(wants, want{slug, app.AccountScope, app.Level})
	}
	if !isAdmin {
		for slug, row := range current {
			if row.AccountScope == connectedapps.ScopeTeam && !seen[slug] {
				writeError(w, http.StatusForbidden, "only workspace admins can remove a team account from an agent")
				return
			}
		}
	}
	var admission featureAdmission
	if teamAddition != "" {
		if admission, ok = h.requireFeatureAddition(w, r, workspaceID, entitlement.FeatureTeamAppAccounts, teamAddition); !ok {
			return
		}
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save agent apps")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if err := qtx.DeleteAgentAppsExcept(ctx, db.DeleteAgentAppsExceptParams{AgentID: agent.ID, Keep: keep}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save agent apps")
		return
	}
	for _, wnt := range wants {
		if _, err := qtx.UpsertAgentApp(ctx, db.UpsertAgentAppParams{
			WorkspaceID: agent.WorkspaceID, AgentID: agent.ID, ToolkitSlug: wnt.slug,
			AccountScope: wnt.scope, Level: wnt.level, CreatedBy: member.UserID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save agent apps")
			return
		}
	}
	if err := qtx.SetAgentComposioToolkitAllowlist(ctx, db.SetAgentComposioToolkitAllowlistParams{ID: agent.ID, Slugs: keep}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save agent apps")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save agent apps")
		return
	}
	admission.admitted(ctx)
	if seen[connectedapps.LarkAppSlug] && agent.RuntimeID.Valid {
		h.nudgeLarkCLIWarmupForRuntime(r, member, agent.WorkspaceID, agent.RuntimeID)
	}
	h.ListAgentApps(w, r)
}

// syncAgentAppsFromAllowlist mirrors a write through the legacy
// composio_toolkit_allowlist field into agent_app: new slugs join as personal
// apps at the default level, missing slugs leave, existing ones keep their
// scope and level.
func syncAgentAppsFromAllowlist(ctx context.Context, q *db.Queries, agent db.Agent, slugs []string, actorID pgtype.UUID) error {
	existing, err := q.ListAgentApps(ctx, agent.ID)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, row := range existing {
		have[row.ToolkitSlug] = true
	}
	keep := []string{}
	for _, s := range slugs {
		slug := connectedapps.NormalizeSlug(s)
		if slug == "" {
			continue
		}
		keep = append(keep, slug)
		if have[slug] {
			continue
		}
		if _, err := q.UpsertAgentApp(ctx, db.UpsertAgentAppParams{
			WorkspaceID: agent.WorkspaceID, AgentID: agent.ID, ToolkitSlug: slug,
			AccountScope: connectedapps.ScopePersonal, Level: connectedapps.DefaultLevel(agent.PermissionMode), CreatedBy: actorID,
		}); err != nil {
			return err
		}
	}
	return q.DeleteAgentAppsExcept(ctx, db.DeleteAgentAppsExceptParams{AgentID: agent.ID, Keep: keep})
}

func (h *Handler) requestResponse(req db.AppActionRequest, viewer pgtype.UUID, viewerIsAdmin bool) AppRequestResponse {
	out := AppRequestResponse{
		ID: uuidToString(req.ID), Kind: req.Kind, Status: req.Status, AgentID: uuidToString(req.AgentID),
		IssueID: uuidToPtr(req.IssueID), ChatSessionID: uuidToPtr(req.ChatSessionID),
		ApproverUserID: uuidToString(req.ApproverUserID), AccountScope: req.AccountScope,
		ToolkitSlug: req.ToolkitSlug, ToolSlug: req.ToolSlug, ActionClass: req.ActionClass, Summary: req.Summary,
		Error: textToPtr(req.Error), Reason: textToPtr(req.Reason),
		ExpiresAt: timestampToString(req.ExpiresAt), DecidedBy: uuidToPtr(req.DecidedBy),
		DecidedAt: timestampToPtr(req.DecidedAt), CreatedAt: timestampToString(req.CreatedAt),
	}
	if req.Kind == connectedapps.KindConnect && req.AccountScope == connectedapps.ScopeTeam {
		out.CanDecide = viewerIsAdmin
	} else {
		out.CanDecide = req.ApproverUserID == viewer
	}
	if req.ApproverUserID == viewer {
		out.Arguments = json.RawMessage(req.Arguments)
		if len(req.ApprovedArguments) > 0 {
			out.ApprovedArguments = json.RawMessage(req.ApprovedArguments)
		}
		if len(req.Result) > 0 {
			out.Result = json.RawMessage(req.Result)
		}
	} else {
		out.Redacted = true
		out.Error = nil
	}
	return out
}

// ListAppRequests (GET /api/app-requests?issue_id= | chat_session_id= |
// pending=mine). Issue requests follow issue visibility; chat requests are
// the chat creator's.
func (h *Handler) ListAppRequests(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	var before pgtype.Timestamptz
	if raw := q.Get("before"); raw != "" {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid before")
			return
		}
		before = pgtype.Timestamptz{Time: t, Valid: true}
	}
	// The first page carries every pending request plus the newest decided
	// ones; `before` pages back through decided history only, so a long
	// history never pushes a pending request out of the list.
	var pending, decided []db.AppActionRequest
	var err error
	switch {
	case q.Get("issue_id") != "":
		issue, ok := h.loadIssueForUser(w, r, q.Get("issue_id"))
		if !ok {
			return
		}
		if !before.Valid {
			pending, err = h.Queries.ListPendingAppActionRequestsForIssue(ctx, db.ListPendingAppActionRequestsForIssueParams{WorkspaceID: workspaceID, IssueID: issue.ID})
		}
		if err == nil {
			decided, err = h.Queries.ListDecidedAppActionRequestsForIssue(ctx, db.ListDecidedAppActionRequestsForIssueParams{
				WorkspaceID: workspaceID, IssueID: issue.ID, Before: before, PageSize: appRequestPageSize,
			})
		}
	case q.Get("chat_session_id") != "":
		sessionID, ok := parseUUIDOrBadRequest(w, q.Get("chat_session_id"), "chat_session_id")
		if !ok {
			return
		}
		session, serr := h.Queries.GetChatSession(ctx, sessionID)
		if serr != nil || session.IsProjectChannel || session.WorkspaceID != workspaceID || session.CreatorID != member.UserID {
			writeError(w, http.StatusNotFound, "chat session not found")
			return
		}
		if !before.Valid {
			pending, err = h.Queries.ListPendingAppActionRequestsForChatSession(ctx, db.ListPendingAppActionRequestsForChatSessionParams{WorkspaceID: workspaceID, ChatSessionID: sessionID})
		}
		if err == nil {
			decided, err = h.Queries.ListDecidedAppActionRequestsForChatSession(ctx, db.ListDecidedAppActionRequestsForChatSessionParams{
				WorkspaceID: workspaceID, ChatSessionID: sessionID, Before: before, PageSize: appRequestPageSize,
			})
		}
	default:
		pending, err = h.Queries.ListPendingAppActionRequestsForApprover(ctx, db.ListPendingAppActionRequestsForApproverParams{WorkspaceID: workspaceID, ApproverUserID: member.UserID, AsAdmin: isAdmin})
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list requests")
		return
	}
	var nextBefore *string
	if len(decided) == appRequestPageSize {
		cursor := decided[len(decided)-1].CreatedAt.Time.UTC().Format(time.RFC3339Nano)
		nextBefore = &cursor
	}
	agentSlugs, err := h.pendingConnectAgentApps(ctx, pending)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list requests")
		return
	}
	out := make([]AppRequestResponse, 0, len(pending)+len(decided))
	// Decided rows arrive newest first; the list reads oldest first.
	for i := len(decided) - 1; i >= 0; i-- {
		out = append(out, h.requestResponse(decided[i], member.UserID, isAdmin))
	}
	for _, row := range pending {
		resp := h.requestResponse(row, member.UserID, isAdmin)
		if slugs, ok := agentSlugs[row.AgentID]; ok {
			resp.AddsApp = !slugs[connectedapps.NormalizeSlug(row.ToolkitSlug)]
		}
		out = append(out, resp)
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": out, "next_before": nextBefore})
}

// pendingConnectAgentApps loads, once per agent, the apps of the agents behind
// pending connect requests.
func (h *Handler) pendingConnectAgentApps(ctx context.Context, rows []db.AppActionRequest) (map[pgtype.UUID]map[string]bool, error) {
	out := map[pgtype.UUID]map[string]bool{}
	for _, row := range rows {
		if row.Kind != connectedapps.KindConnect || row.Status != "pending" || !row.TaskID.Valid {
			continue
		}
		if _, done := out[row.AgentID]; done {
			continue
		}
		apps, err := h.Queries.ListAgentApps(ctx, row.AgentID)
		if err != nil {
			return nil, err
		}
		slugs := map[string]bool{}
		for _, app := range apps {
			slugs[connectedapps.NormalizeSlug(app.ToolkitSlug)] = true
		}
		out[row.AgentID] = slugs
	}
	return out, nil
}

// appRequestPageSize is how many decided requests one list page carries.
const appRequestPageSize = 50

func writeDecisionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, connectedapps.ErrRequestNotFound):
		writeError(w, http.StatusNotFound, "request not found")
	case errors.Is(err, connectedapps.ErrNotApprover):
		writeError(w, http.StatusForbidden, "only the person asked can decide")
	case errors.Is(err, connectedapps.ErrNotPending):
		writeError(w, http.StatusConflict, "request is no longer pending")
	case errors.Is(err, connectedapps.ErrAppNotConfigured):
		writeFeatureDisabled(w, "apps_not_configured", "this app is not configured on this server")
	case errors.Is(err, connectedapps.ErrAccountMissing):
		writeError(w, http.StatusConflict, "connect the account first")
	case errors.Is(err, connectedapps.ErrNoLongerAllowed):
		writeError(w, http.StatusForbidden, "you can no longer use this agent; the request was withdrawn")
	case errors.Is(err, connectedapps.ErrCannotAddApp):
		writeError(w, http.StatusForbidden, "you cannot add this app to the agent; the request was withdrawn")
	case errors.Is(err, connectedapps.ErrRateLimited):
		writeError(w, http.StatusTooManyRequests, "this account reached its per-minute call limit; approve again in a minute")
	default:
		writeError(w, http.StatusInternalServerError, "failed to decide")
	}
}

// ApproveAppRequest (POST /api/app-requests/{id}/approve). The approver may
// send edited arguments; Multica runs the call and resumes the agent.
func (h *Handler) ApproveAppRequest(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "request id")
	if !ok {
		return
	}
	var req struct {
		Arguments map[string]any `json:"arguments"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	row, err := h.ConnectedApps.Approve(r.Context(), workspaceID, member.UserID, id, req.Arguments)
	if err != nil {
		writeDecisionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.requestResponse(row, member.UserID, isAdmin))
}

// RejectAppRequest (POST /api/app-requests/{id}/reject).
func (h *Handler) RejectAppRequest(w http.ResponseWriter, r *http.Request) {
	if !h.appsReady(w, r) {
		return
	}
	member, workspaceID, isAdmin, ok := h.appsMember(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "request id")
	if !ok {
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	row, err := h.ConnectedApps.Reject(r.Context(), workspaceID, member.UserID, id, req.Reason)
	if err != nil {
		writeDecisionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.requestResponse(row, member.UserID, isAdmin))
}

// AppsGateway (POST /api/apps/mcp) is the MCP endpoint runs reach their apps
// through. It authenticates with the run's bearer token, not a session.
func (h *Handler) AppsGateway(w http.ResponseWriter, r *http.Request) {
	if h.ConnectedApps == nil || !h.composioMCPAppsEnabled(r.Context()) {
		http.Error(w, "connected apps are not configured", http.StatusServiceUnavailable)
		return
	}
	h.ConnectedApps.ServeHTTP(w, r)
}

// CanActFor applies the rule that admits a new run of the agent to the
// authorizing human, or to a system principal when no human originator exists.
func (h *Handler) CanActFor(ctx context.Context, workspaceID, agentID, userID pgtype.UUID) bool {
	agent, err := h.Queries.GetAgent(ctx, agentID)
	if err != nil || agent.WorkspaceID != workspaceID || agent.ArchivedAt.Valid {
		return false
	}
	if !userID.Valid {
		return h.canInvokeAgent(ctx, agent, "system", "", "", uuidToString(workspaceID))
	}
	uid := uuidToString(userID)
	return h.canInvokeAgent(ctx, agent, "member", uid, uid, uuidToString(workspaceID))
}

// CanManageAgent applies canManageAgent's rule outside a request: the agent's
// owner or a workspace owner/admin may edit it.
func (h *Handler) CanManageAgent(ctx context.Context, workspaceID, agentID, userID pgtype.UUID) bool {
	if !userID.Valid {
		return false
	}
	agent, err := h.Queries.GetAgent(ctx, agentID)
	if err != nil || agent.WorkspaceID != workspaceID || agent.ArchivedAt.Valid {
		return false
	}
	member, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: userID, WorkspaceID: workspaceID})
	if err != nil || !roleAllowed(member.Role, "owner", "admin", "member") {
		return false
	}
	return roleAllowed(member.Role, "owner", "admin") || agent.OwnerID == userID
}

// ResumeAfterDecision implements connectedapps.Resumer: a run on the issue,
// or a message in the chat from the person who decided.
func (h *Handler) ResumeAfterDecision(ctx context.Context, req db.AppActionRequest, actorID pgtype.UUID, note string) error {
	if req.IssueID.Valid {
		return h.TaskService.EnqueueAppDecisionRun(ctx, req.IssueID, req.AgentID, actorID, req.ID, note)
	}
	if !req.ChatSessionID.Valid {
		return nil
	}
	session, err := h.Queries.GetChatSession(ctx, req.ChatSessionID)
	if err != nil {
		return err
	}
	agent, err := h.Queries.GetAgent(ctx, session.AgentID)
	if err != nil {
		return err
	}
	content := "[Multica] " + strings.TrimSpace(note)
	sent, err := h.TaskService.SendDirectChatMessage(ctx, session, agent, actorID, content, nil, "member", actorID)
	if err != nil {
		return err
	}
	workspaceID := uuidToString(session.WorkspaceID)
	sessionID := uuidToString(session.ID)
	h.publishChat(protocol.EventChatMessage, workspaceID, "member", uuidToString(actorID), sessionID, protocol.ChatMessagePayload{
		ChatSessionID: sessionID,
		MessageID:     uuidToString(sent.Message.ID),
		Role:          "user",
		Content:       content,
		TaskID:        uuidToString(sent.Task.ID),
		CreatedAt:     timestampToString(sent.Message.CreatedAt),
	})
	return nil
}
