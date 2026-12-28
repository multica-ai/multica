package connectedapps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	composiointeg "github.com/multica-ai/multica/server/internal/integrations/composio"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/internal/util"
	sdk "github.com/multica-ai/multica/server/pkg/composio"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// GatewayServerName is the MCP server name every run sees its apps under.
const GatewayServerName = "multica_apps"

// GatewayPath is the API route of the MCP gateway.
const GatewayPath = "/api/apps/mcp"

// Provider tags gateway-served apps in a run's connected-app metadata.
const Provider = "multica"

// RequestTTL is how long a confirmation waits before it expires.
const RequestTTL = 24 * time.Hour

// ConnectRequestTTL is how long a connection request waits. Connecting an
// account can need someone else (an IT admin approving the OAuth app), so it
// waits longer than a confirmation.
const ConnectRequestTTL = 7 * 24 * time.Hour

// TeamAskTTL is how long a member's ask for a team account stays open. No
// run waits on it, so it lasts until an admin gets to it.
const TeamAskTTL = 30 * 24 * time.Hour

// DefaultCallsPerMinute caps the calls one account runs per minute.
const DefaultCallsPerMinute = 30

func requestTTL(kind string) time.Duration {
	if kind == KindConnect {
		return ConnectRequestTTL
	}
	return RequestTTL
}

// tokenTTL bounds a gateway token. The task status check is the real bound;
// this only caps a token that leaks from a run that never finishes.
const tokenTTL = 26 * time.Hour

// Errors surfaced to the HTTP layer.
var (
	ErrRequestNotFound  = errors.New("connectedapps: request not found")
	ErrNotApprover      = errors.New("connectedapps: only the approver can decide")
	ErrNotPending       = errors.New("connectedapps: request is no longer pending")
	ErrAccountMissing   = errors.New("connectedapps: account not connected")
	ErrAppNotConfigured = errors.New("connectedapps: app provider not configured")
	// ErrNoLongerAllowed: the approver left the workspace or lost access to
	// the agent while the request waited. The request is withdrawn.
	ErrNoLongerAllowed = errors.New("connectedapps: the approver can no longer use this agent")
	// ErrRateLimited: the account used its per-minute budget. The request
	// stays pending, so approving again a minute later runs it.
	ErrRateLimited = errors.New("connectedapps: the account is over its per-minute call budget")
	// ErrCannotAddApp: approving a request for an app the agent does not
	// have adds the app, and the approver may not edit the agent or the
	// catalog no longer allows the app. The request is withdrawn.
	ErrCannotAddApp = errors.New("connectedapps: the approver cannot add apps to this agent")
)

// Resumer continues the agent's work after a person decides on a request: a
// new run on the issue, or a message in the chat.
type Resumer interface {
	ResumeAfterDecision(ctx context.Context, req db.AppActionRequest, actorID pgtype.UUID, note string) error
	// CanActFor reports whether userID may still run agentID in the
	// workspace, by the same rule that admits a new run. An invalid userID
	// checks a system principal with no human originator.
	CanActFor(ctx context.Context, workspaceID, agentID, userID pgtype.UUID) bool
	// CanManageAgent reports whether userID may edit agentID, and so add
	// apps to it, by the same rule as the agent settings.
	CanManageAgent(ctx context.Context, workspaceID, agentID, userID pgtype.UUID) bool
}

// Config wires a Service.
type Config struct {
	Queries *db.Queries
	// TxStarter writes an app an approval adds to an agent together with
	// the agent's legacy allowlist. Without it, such approvals fail.
	TxStarter TxStarter
	Composio  *composiointeg.Service
	// TokenSecret signs gateway tokens. Derive it with DeriveTokenSecret.
	TokenSecret []byte
	// PublicBaseURL is the API's public origin, e.g. "https://api.multica.ai".
	PublicBaseURL string
	Bus           *events.Bus
	Now           func() time.Time
	// CallsPerMinute caps the calls one account runs per minute;
	// DefaultCallsPerMinute when zero.
	CallsPerMinute int
	// SecretBox seals native and remote app credentials at rest. DB runs
	// their refresh. Both are required to enable these apps.
	SecretBox Sealer
	DB        TxStarter
	// CallQuota meters the calls sent to Composio against the workspace's
	// monthly allowance. Nil, as without Multica Cloud, meters nothing.
	CallQuota CallQuota
	// RemoteApps overrides BuiltinRemoteApps; RemoteUpstream and LarkUpstream
	// override the network clients. All are for tests.
	RemoteApps     []RemoteApp
	RemoteUpstream RemoteUpstream
	LarkUpstream   LarkUpstream
}

// Service is the connected-apps runtime: overlay, gateway, and confirmations.
type Service struct {
	q          *db.Queries
	tx         TxStarter
	composio   *composiointeg.Service
	secret     []byte
	gatewayURL string
	bus        *events.Bus
	now        func() time.Time
	resumer    Resumer
	perMinute  int
	quota      CallQuota
	remote     *remoteSupport
	lark       *larkSupport
}

// New returns a Service, or an error when a required dependency is missing.
func New(cfg Config) (*Service, error) {
	if cfg.Queries == nil {
		return nil, errors.New("connectedapps: queries are required")
	}
	if len(cfg.TokenSecret) == 0 {
		return nil, errors.New("connectedapps: token secret is required")
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/")
	if base == "" {
		return nil, errors.New("connectedapps: public base url is required")
	}
	lark := newLarkSupport(cfg, base)
	if cfg.Composio == nil && lark == nil {
		return nil, errors.New("connectedapps: at least one app provider is required")
	}
	// The remote OAuth callback still uses Composio's browser redirects.
	var remote *remoteSupport
	if cfg.Composio != nil {
		remote = newRemoteSupport(cfg, base)
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	perMinute := cfg.CallsPerMinute
	if perMinute <= 0 {
		perMinute = DefaultCallsPerMinute
	}
	return &Service{
		q:          cfg.Queries,
		tx:         cfg.TxStarter,
		composio:   cfg.Composio,
		secret:     cfg.TokenSecret,
		gatewayURL: base + GatewayPath,
		bus:        cfg.Bus,
		now:        now,
		perMinute:  perMinute,
		quota:      cfg.CallQuota,
		remote:     remote,
		lark:       lark,
	}, nil
}

// SetResumer installs how agents are resumed after a decision.
func (s *Service) SetResumer(r Resumer) { s.resumer = r }

// AppConfigured reports whether the server has a provider for slug. Built-in
// slugs never fall back to Composio. The workspace catalog is a separate gate.
func (s *Service) AppConfigured(slug string) bool {
	if IsBuiltinCLIApp(slug) {
		return s.IsCLIApp(slug)
	}
	if _, ok := s.RemoteApp(slug); ok {
		return true
	}
	return s.composio != nil && !IsBuiltinRemoteApp(slug)
}

// Catalog is which apps a workspace lets its members use.
type Catalog struct {
	Mode string
	// Allowed lists the apps of a custom catalog.
	Allowed []string
}

// Allows reports whether the catalog permits slug.
func (c Catalog) Allows(slug string) bool {
	switch c.Mode {
	case CatalogCurated:
		_, ok := Curated(slug)
		return ok
	case CatalogCustom:
		slug = NormalizeSlug(slug)
		for _, allowed := range c.Allowed {
			if NormalizeSlug(allowed) == slug {
				return true
			}
		}
		return false
	}
	return true
}

// Catalog returns the workspace's catalog, every app by default.
func (s *Service) Catalog(ctx context.Context, workspaceID pgtype.UUID) Catalog {
	row, err := s.q.GetWorkspaceAppSetting(ctx, workspaceID)
	if err != nil {
		return Catalog{Mode: CatalogAll}
	}
	switch row.CatalogMode {
	case CatalogCurated:
		return Catalog{Mode: CatalogCurated}
	case CatalogCustom:
		return Catalog{Mode: CatalogCustom, Allowed: row.AllowedToolkits}
	}
	return Catalog{Mode: CatalogAll}
}

// ClassOverrides returns the workspace's class corrections for one app, keyed
// by upper-case tool slug.
func (s *Service) ClassOverrides(ctx context.Context, workspaceID pgtype.UUID, slug string) map[string]string {
	rows, err := s.q.ListAppToolClassOverrides(ctx, db.ListAppToolClassOverridesParams{
		WorkspaceID: workspaceID, ToolkitSlug: NormalizeSlug(slug),
	})
	out := make(map[string]string, len(rows))
	if err != nil {
		return out
	}
	for _, row := range rows {
		out[strings.ToUpper(row.ToolSlug)] = row.ActionClass
	}
	return out
}

// classify is Classify with the workspace's corrections applied first.
func (s *Service) classify(ctx context.Context, workspaceID pgtype.UUID, slug string, tool *sdk.Tool) string {
	class, err := s.q.GetAppToolClassOverride(ctx, db.GetAppToolClassOverrideParams{
		WorkspaceID: workspaceID, ToolkitSlug: NormalizeSlug(slug), ToolSlug: strings.ToUpper(tool.Slug),
	})
	if err == nil {
		return class
	}
	return Classify(slug, tool.Slug, tool.Tags)
}

type gatewayServer struct {
	Type    string            `json:"type"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

type gatewayOverlay struct {
	MCPServers map[string]gatewayServer `json:"mcpServers"`
}

// BuildTaskOverlayWithQueries scopes the app, account and policy reads to the
// caller's transaction without changing the shared service's query handle.
func (s *Service) BuildTaskOverlayWithQueries(ctx context.Context, q *db.Queries, originatorUserID pgtype.UUID, agent db.Agent) (runtimeapps.MCPOverlayResult, error) {
	scoped := *s
	scoped.q = q
	return scoped.BuildTaskOverlay(ctx, originatorUserID, agent)
}

// BuildTaskOverlay is the enqueue-time overlay for a run of agent. It carries
// no credential: only the gateway address and which apps the agent has. The
// claim handler adds the run's token (AuthorizeOverlay) once the task id is
// final. A run a person started gets the gateway even when the agent has no
// apps, so it can ask that person for its first one. A zero result means
// there is nothing to mount.
func (s *Service) BuildTaskOverlay(ctx context.Context, originatorUserID pgtype.UUID, agent db.Agent) (runtimeapps.MCPOverlayResult, error) {
	apps, err := s.q.ListAgentApps(ctx, agent.ID)
	if err != nil {
		return runtimeapps.MCPOverlayResult{}, fmt.Errorf("connectedapps: list agent apps: %w", err)
	}
	if len(apps) == 0 && !originatorUserID.Valid {
		return runtimeapps.MCPOverlayResult{}, nil
	}
	catalog := s.Catalog(ctx, agent.WorkspaceID)
	team, err := s.activeTeamAccounts(ctx, agent.WorkspaceID)
	if err != nil {
		return runtimeapps.MCPOverlayResult{}, err
	}
	personal := map[string]db.UserComposioConnection{}
	if originatorUserID.Valid {
		if personal, err = s.activePersonalAccounts(ctx, agent.WorkspaceID, originatorUserID); err != nil {
			return runtimeapps.MCPOverlayResult{}, err
		}
	}
	servers := map[string]gatewayServer{GatewayServerName: {Type: "http", URL: s.gatewayURL}}
	meta := make([]runtimeapps.ConnectedApp, 0, len(apps))

	// Batch-load all applicable action rules (team + triggering member's
	// personal rules) for the allowed toolkits in one query instead of N queries.
	allowedSlugs := make([]string, 0, len(apps))
	seenSlugs := make(map[string]struct{}, len(apps))
	for _, app := range apps {
		if !s.AppConfigured(app.ToolkitSlug) || !catalog.Allows(app.ToolkitSlug) {
			continue
		}
		slug := NormalizeSlug(app.ToolkitSlug)
		if _, dup := seenSlugs[slug]; !dup {
			seenSlugs[slug] = struct{}{}
			allowedSlugs = append(allowedSlugs, slug)
		}
	}
	type ruleBucketKey struct {
		slug  string
		owner pgtype.UUID
	}
	rulesByKey := make(map[ruleBucketKey][]db.AppActionRule)
	overridesBySlug := make(map[string]map[string]string)
	if len(allowedSlugs) > 0 && s.q != nil {
		if allRules, ruleErr := s.q.ListAppActionRulesForRun(ctx, db.ListAppActionRulesForRunParams{
			WorkspaceID:  agent.WorkspaceID,
			ToolkitSlugs: allowedSlugs,
			OwnerUserID:  originatorUserID,
		}); ruleErr == nil {
			for _, r := range allRules {
				k := ruleBucketKey{slug: NormalizeSlug(r.ToolkitSlug), owner: r.OwnerUserID}
				rulesByKey[k] = append(rulesByKey[k], r)
			}
		}
		if allOverrides, ovErr := s.q.ListAppToolClassOverridesForRun(ctx, db.ListAppToolClassOverridesForRunParams{
			WorkspaceID:  agent.WorkspaceID,
			ToolkitSlugs: allowedSlugs,
		}); ovErr == nil {
			for _, ov := range allOverrides {
				slug := NormalizeSlug(ov.ToolkitSlug)
				if overridesBySlug[slug] == nil {
					overridesBySlug[slug] = make(map[string]string)
				}
				overridesBySlug[slug][strings.ToUpper(ov.ToolSlug)] = ov.ActionClass
			}
		}
	}

	for _, app := range apps {
		if !s.AppConfigured(app.ToolkitSlug) || !catalog.Allows(app.ToolkitSlug) {
			continue
		}
		slug := NormalizeSlug(app.ToolkitSlug)
		provider, serverName, name := Provider, GatewayServerName, runtimeapps.DisplayNameForToolkitSlug(slug)
		status := "not_connected"
		level := app.Level
		if level == LevelConfirmWrites {
			level = LevelWrite
		}
		var cliBrand, cliAppID, cliProxyURL, policyDigest string
		var cliDomains []string
		if remote, ok := s.RemoteApp(slug); ok {
			// A remote app is mounted as its own MCP server named after
			// the app, so its tools keep their names and schemas. The
			// entry replaces a same-named server from the runtime's local
			// config for this run.
			provider, serverName, name = RemoteProvider, remote.Slug, remote.Name
			servers[remote.Slug] = gatewayServer{Type: "http", URL: s.remoteGatewayURL(remote.Slug)}
			if acct, row, err := s.resolveRemoteConnection(ctx, agent.WorkspaceID, originatorUserID, slug, app.AccountScope); err == nil {
				status = "connected"
				policyDigest = computeActionPolicyDigest(
					acct.scope, level, util.UUIDToString(acct.connectionID), "",
					remoteConnectionRevision(row), acct.owner,
					rulesByKey[ruleBucketKey{slug: slug, owner: acct.owner}],
					overridesBySlug[slug],
				)
			}
		} else if s.IsCLIApp(slug) {
			provider, serverName, name = CLIProvider, "lark-cli", LarkAppName
			cliProxyURL = s.larkProxyURL()
			if acct, conn, err := s.resolveLarkAccount(ctx, agent.WorkspaceID, originatorUserID, app.AccountScope); err == nil {
				status = "connected"
				cliBrand = conn.Brand
				cliAppID = conn.AppID
				cliDomains = DomainsFromScopes(conn.GrantedScopes)
				policyDigest = larkPolicyDigest(acct.scope, level, conn)
			}
		} else if app.AccountScope == ScopeTeam {
			if row, ok := team[app.ToolkitSlug]; ok {
				status = "connected"
				policyDigest = computeActionPolicyDigest(
					ScopeTeam, level, util.UUIDToString(row.ID), row.ConnectedAccountID,
					composioConnectionRevision(row.AuthConfigID, row.UpdatedAt), pgtype.UUID{},
					rulesByKey[ruleBucketKey{slug: slug, owner: pgtype.UUID{}}],
					overridesBySlug[slug],
				)
			}
		} else if row, ok := personal[app.ToolkitSlug]; ok {
			status = "connected"
			policyDigest = computeActionPolicyDigest(
				ScopePersonal, level, util.UUIDToString(row.ID), row.ConnectedAccountID,
				composioConnectionRevision(row.AuthConfigID, row.UpdatedAt), originatorUserID,
				rulesByKey[ruleBucketKey{slug: slug, owner: originatorUserID}],
				overridesBySlug[slug],
			)
		}
		meta = append(meta, runtimeapps.ConnectedApp{
			Provider:      provider,
			ServerName:    serverName,
			ToolkitSlug:   app.ToolkitSlug,
			ToolkitName:   name,
			AccountScope:  app.AccountScope,
			Level:         level,
			AccountStatus: status,
			PolicyDigest:  policyDigest,
			CLIBrand:      cliBrand,
			CLIAppID:      cliAppID,
			CLIProxyURL:   cliProxyURL,
			CLIDomains:    cliDomains,
		})
	}
	if len(meta) == 0 && !originatorUserID.Valid {
		return runtimeapps.MCPOverlayResult{}, nil
	}
	raw, err := json.Marshal(gatewayOverlay{MCPServers: servers})
	if err != nil {
		return runtimeapps.MCPOverlayResult{}, err
	}
	return runtimeapps.MCPOverlayResult{MCPOverlay: raw, ConnectedApps: meta}, nil
}

func (s *Service) remoteGatewayURL(slug string) string {
	return s.gatewayURL + "/" + slug
}

func formatPolicyTimestamp(ts pgtype.Timestamptz) string {
	if !ts.Valid {
		return ""
	}
	return ts.Time.UTC().Format(time.RFC3339Nano)
}

// remoteConnectionRevision captures in-place OAuth re-authorization metadata on
// a remote_app_connection row whose primary key ID stays unchanged across
// UpsertRemoteAppConnection conflicts. Routine background token refreshes only
// update access_token/refresh_token/expires_at/updated_at (not connected_at,
// connected_by, or oauth_client_id), so warm sessions stay hot until an actual
// re-authorization occurs.
func remoteConnectionRevision(row db.RemoteAppConnection) string {
	return util.UUIDToString(row.OauthClientID) + "|" + util.UUIDToString(row.ConnectedBy) + "|" + formatPolicyTimestamp(row.ConnectedAt)
}

func composioConnectionRevision(authConfigID string, updatedAt pgtype.Timestamptz) string {
	return strings.TrimSpace(authConfigID) + "|" + formatPolicyTimestamp(updatedAt)
}

func computeActionPolicyDigest(
	scope, level, connectionID, externalAccountID, connectionRevision string,
	owner pgtype.UUID,
	rules []db.AppActionRule,
	classOverrides map[string]string,
) string {
	h := sha256.New()
	write := func(v string) {
		_, _ = h.Write([]byte(v))
		_, _ = h.Write([]byte{0})
	}
	write(scope)
	write(level)
	write(connectionID)
	write(externalAccountID)
	write(connectionRevision)
	if owner.Valid {
		write(util.UUIDToString(owner))
	} else {
		write("")
	}
	if len(rules) > 0 {
		pairs := make([]string, 0, len(rules))
		for _, r := range rules {
			pairs = append(pairs, r.ActionClass+"="+r.Policy)
		}
		sort.Strings(pairs)
		for _, pair := range pairs {
			write("rule:" + pair)
		}
	}
	if len(classOverrides) > 0 {
		pairs := make([]string, 0, len(classOverrides))
		for toolSlug, actionClass := range classOverrides {
			pairs = append(pairs, strings.ToUpper(toolSlug)+"="+actionClass)
		}
		sort.Strings(pairs)
		for _, pair := range pairs {
			write("class:" + pair)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func larkPolicyDigest(scope, level string, conn db.LarkAppConnection) string {
	h := sha256.New()
	write := func(v string) {
		_, _ = h.Write([]byte(v))
		_, _ = h.Write([]byte{0})
	}
	write(scope)
	write(level)
	write(util.UUIDToString(conn.ID))
	write(strconv.FormatInt(conn.AuthVersion, 10))
	write(formatPolicyTimestamp(conn.ConnectedAt))
	write(strings.TrimSpace(conn.Brand))
	write(strings.TrimSpace(conn.AppID))
	write(strings.TrimSpace(conn.OpenID))
	scopes := strings.Fields(conn.GrantedScopes)
	sort.Strings(scopes)
	for _, sc := range scopes {
		write(sc)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// AuthorizeOverlay adds a token for taskID to every gateway entry of a stored
// overlay: the meta gateway and each remote app's server. Overlays without a
// gateway entry are returned unchanged.
func (s *Service) AuthorizeOverlay(overlay []byte, taskID pgtype.UUID) ([]byte, error) {
	var parsed struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if err := json.Unmarshal(overlay, &parsed); err != nil {
		return nil, err
	}
	if _, ok := parsed.MCPServers[GatewayServerName]; !ok {
		return overlay, nil
	}
	token, err := SignTaskToken(s.secret, util.UUIDToString(taskID), s.now().Add(tokenTTL))
	if err != nil {
		return nil, err
	}
	for name, entry := range parsed.MCPServers {
		url := s.gatewayURL
		if name != GatewayServerName {
			var server gatewayServer
			if err := json.Unmarshal(entry, &server); err != nil || server.URL != s.remoteGatewayURL(name) {
				continue
			}
			url = server.URL
		}
		raw, err := json.Marshal(gatewayServer{
			Type: "http", URL: url, Headers: map[string]string{"Authorization": "Bearer " + token},
		})
		if err != nil {
			return nil, err
		}
		parsed.MCPServers[name] = raw
	}
	return json.Marshal(map[string]any{"mcpServers": parsed.MCPServers})
}

// MintTaskToken signs a task-scoped apps gateway token for daemon-managed
// brokers (such as the local Lark auth sidecar).
func (s *Service) MintTaskToken(taskID pgtype.UUID) (string, error) {
	return SignTaskToken(s.secret, util.UUIDToString(taskID), s.now().Add(tokenTTL))
}

func (s *Service) activeTeamAccounts(ctx context.Context, workspaceID pgtype.UUID) (map[string]db.WorkspaceComposioConnection, error) {
	if s.composio == nil {
		return nil, nil
	}
	rows, err := s.q.ListWorkspaceComposioConnections(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("connectedapps: list team accounts: %w", err)
	}
	out := map[string]db.WorkspaceComposioConnection{}
	for _, row := range rows {
		slug := NormalizeSlug(row.ToolkitSlug)
		if row.Status != "active" {
			continue
		}
		if _, dup := out[slug]; !dup {
			out[slug] = row
		}
	}
	return out, nil
}

func (s *Service) activePersonalAccounts(ctx context.Context, workspaceID, userID pgtype.UUID) (map[string]db.UserComposioConnection, error) {
	if s.composio == nil {
		return nil, nil
	}
	rows, err := s.q.ListActiveUserComposioConnections(ctx, db.ListActiveUserComposioConnectionsParams{UserID: userID, WorkspaceID: workspaceID})
	if err != nil {
		return nil, fmt.Errorf("connectedapps: list personal accounts: %w", err)
	}
	out := map[string]db.UserComposioConnection{}
	for _, row := range rows {
		slug := NormalizeSlug(row.ToolkitSlug)
		if _, dup := out[slug]; !dup {
			out[slug] = row
		}
	}
	return out, nil
}

// account is the connected account one call acts through.
type account struct {
	scope              string
	connectedAccountID string
	composioUserID     string
	connectionID       pgtype.UUID
	// owner is the member whose personal account it is; invalid for team.
	owner pgtype.UUID
	// remote marks a remote MCP app account; connectionID is then a
	// remote_app_connection row.
	remote bool
	// cli marks a native CLI app account (e.g. lark_app_connection).
	cli bool
}

// resolveAccount finds the account an app acts as for a run: the workspace's
// team account, or the personal account of the member who triggered the run.
func (s *Service) resolveAccount(ctx context.Context, workspaceID, triggeredBy pgtype.UUID, slug, scope string) (account, error) {
	if _, ok := s.RemoteApp(slug); ok {
		return s.resolveRemoteAccount(ctx, workspaceID, triggeredBy, NormalizeSlug(slug), scope)
	}
	if s.IsCLIApp(slug) {
		acct, _, err := s.resolveLarkAccount(ctx, workspaceID, triggeredBy, scope)
		return acct, err
	}
	if scope == ScopeTeam {
		team, err := s.activeTeamAccounts(ctx, workspaceID)
		if err != nil {
			return account{}, err
		}
		row, ok := team[slug]
		if !ok {
			return account{}, ErrAccountMissing
		}
		return account{scope: ScopeTeam, connectedAccountID: row.ConnectedAccountID, composioUserID: row.ComposioUserID, connectionID: row.ID}, nil
	}
	if !triggeredBy.Valid {
		return account{}, ErrAccountMissing
	}
	personal, err := s.activePersonalAccounts(ctx, workspaceID, triggeredBy)
	if err != nil {
		return account{}, err
	}
	row, ok := personal[slug]
	if !ok {
		return account{}, ErrAccountMissing
	}
	return account{scope: ScopePersonal, connectedAccountID: row.ConnectedAccountID, composioUserID: row.ComposioUserID, connectionID: row.ID, owner: triggeredBy}, nil
}

// accountRule returns the account owner's rule for one class, or "".
func (s *Service) accountRule(ctx context.Context, workspaceID pgtype.UUID, slug string, acct account, class string) (string, error) {
	rules, err := s.q.ListAppActionRules(ctx, db.ListAppActionRulesParams{
		WorkspaceID: workspaceID,
		ToolkitSlug: slug,
		OwnerUserID: acct.owner,
	})
	if err != nil {
		return "", fmt.Errorf("connectedapps: list rules: %w", err)
	}
	for _, r := range rules {
		if r.ActionClass == class {
			return r.Policy, nil
		}
	}
	return "", nil
}

func (s *Service) touch(ctx context.Context, workspaceID pgtype.UUID, acct account) {
	if acct.remote {
		_ = s.q.TouchRemoteAppConnection(ctx, acct.connectionID)
		return
	}
	if acct.cli {
		_ = s.q.TouchLarkAppConnection(ctx, acct.connectionID)
		return
	}
	if acct.scope == ScopeTeam {
		_ = s.q.TouchWorkspaceComposioConnection(ctx, db.TouchWorkspaceComposioConnectionParams{ID: acct.connectionID, WorkspaceID: workspaceID})
		return
	}
	_ = s.q.TouchUserComposioConnection(ctx, db.TouchUserComposioConnectionParams{ID: acct.connectionID, UserID: acct.owner})
}

type toolCall struct {
	workspaceID, taskID, agentID, issueID, chatSessionID, triggeredBy pgtype.UUID
	acct                                                              account
	toolkit, tool, class, outcome                                     string
	requestID                                                         pgtype.UUID
	err                                                               string
	// meteredPeriod is the start of the period the monthly app call allowance
	// counted the call in; zero when it was not counted.
	meteredPeriod time.Time
}

// Upstream errors can contain tool arguments or private app data. Log only
// fixed failure classes and the local identifiers needed to find the call.
func logExecutionFailure(ctx context.Context, c toolCall, errorClass string) {
	slog.WarnContext(ctx, "connectedapps: tool execution failed",
		"workspace_id", util.UUIDToString(c.workspaceID),
		"task_id", util.UUIDToString(c.taskID),
		"request_id", util.UUIDToString(c.requestID),
		"toolkit", c.toolkit, "tool", c.tool,
		"account_scope", c.acct.scope, "error_class", errorClass)
}

func (s *Service) recordCall(ctx context.Context, c toolCall) {
	scope := c.acct.scope
	if scope == "" {
		scope = ScopePersonal
	}
	_ = s.q.InsertAppToolCall(ctx, db.InsertAppToolCallParams{
		WorkspaceID:        c.workspaceID,
		TaskID:             c.taskID,
		AgentID:            c.agentID,
		IssueID:            c.issueID,
		ChatSessionID:      c.chatSessionID,
		TriggeredBy:        c.triggeredBy,
		AccountScope:       scope,
		AccountOwnerUserID: c.acct.owner,
		ToolkitSlug:        c.toolkit,
		ToolSlug:           c.tool,
		ActionClass:        c.class,
		Outcome:            c.outcome,
		RequestID:          c.requestID,
		Error:              pgtype.Text{String: c.err, Valid: c.err != ""},
		MeteredPeriodStart: pgtype.Timestamptz{Time: c.meteredPeriod, Valid: !c.meteredPeriod.IsZero()},
	})
	if s.bus != nil && c.issueID.Valid {
		s.bus.Publish(events.Event{
			Type:        EventCallCreated,
			WorkspaceID: util.UUIDToString(c.workspaceID),
			ActorType:   "agent",
			ActorID:     util.UUIDToString(c.agentID),
			Payload:     map[string]any{"issue_id": util.UUIDToString(c.issueID)},
		})
	}
}

// overLimit reports whether acct already ran its per-minute share of calls.
func (s *Service) overLimit(ctx context.Context, workspaceID pgtype.UUID, slug string, acct account) bool {
	n, err := s.q.CountRecentAppAccountCalls(ctx, db.CountRecentAppAccountCallsParams{
		WorkspaceID:  workspaceID,
		ToolkitSlug:  slug,
		AccountScope: acct.scope,
		Owner:        acct.owner,
		Since:        pgtype.Timestamptz{Time: s.now().Add(-time.Minute), Valid: true},
	})
	return err == nil && n >= int64(s.perMinute)
}

// firstBlock reports whether this is the run's first blocked call of a tool,
// so the person who triggered it is told once, not on every retry.
func (s *Service) firstBlock(ctx context.Context, c toolCall) bool {
	if !c.taskID.Valid {
		return true
	}
	seen, err := s.q.HasBlockedAppToolCall(ctx, db.HasBlockedAppToolCallParams{
		WorkspaceID: c.workspaceID, ToolkitSlug: c.toolkit, TaskID: c.taskID, ToolSlug: c.tool,
		Since: pgtype.Timestamptz{Time: s.now().Add(-tokenTTL), Valid: true},
	})
	return err == nil && !seen
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
