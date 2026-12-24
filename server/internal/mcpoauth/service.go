// Package mcpoauth implements Multica's OAuth 2.1 Authorization Server for the
// public MCP gateway (MUL-10948): RFC 9728 Protected Resource Metadata,
// RFC 8414 Authorization Server Metadata, RFC 7591 Dynamic Client Registration
// (DCR), OAuth 2.1 Authorization Code + PKCE S256, Refresh Token Rotation with
// reuse detection, RFC 7009 Revocation, and authenticated human consent/grant
// management endpoints.
package mcpoauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/net/idna"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	AccessTokenPrefix  = "moa_"
	RefreshTokenPrefix = "mor_"
	AuthCodePrefix     = "mocd_"
	ClientIDPrefix     = "moc_"
	ClientSecretPrefix = "mocs_"

	accessTokenTTL  = 1 * time.Hour
	refreshTokenTTL = 30 * 24 * time.Hour
	authCodeTTL     = 60 * time.Second

	maxBodyBytes     = 64 << 10 // 64 KiB
	maxRedirectURIs  = 10
	maxClientNameLen = 100
)

// deniedRedirectSchemes blocks dangerous or non-callback URI schemes per
// RFC 8252 §7.1 while allowing any valid native/desktop custom scheme
// (e.g. cursor://, opencode://, com.example.app:/callback).
var deniedRedirectSchemes = map[string]bool{
	"javascript": true,
	"data":       true,
	"file":       true,
	"vbscript":   true,
	"blob":       true,
	"about":      true,
	"ftp":        true,
	"mailto":     true,
	"tel":        true,
}

// Config configures the MCP OAuth 2.1 service.
type Config struct {
	Queries      *db.Queries
	Pool         *pgxpool.Pool
	AppURL       string
	PublicAPIURL string
}

// Service serves MCP OAuth 2.1 discovery, registration, token, revocation, and
// human-authenticated consent & grant management endpoints.
type Service struct {
	queries      *db.Queries
	pool         *pgxpool.Pool
	appURL       string
	publicAPIURL string
}

// New constructs a new MCP OAuth 2.1 Service.
func New(cfg Config) *Service {
	return &Service{
		queries:      cfg.Queries,
		pool:         cfg.Pool,
		appURL:       strings.TrimRight(strings.TrimSpace(cfg.AppURL), "/"),
		publicAPIURL: strings.TrimRight(strings.TrimSpace(cfg.PublicAPIURL), "/"),
	}
}

// PublicOrigin resolves the canonical API origin for OAuth metadata & resource
// identifiers. Prefers configured PublicAPIURL, falling back to the incoming
// request's scheme and Host header (honoring X-Forwarded-Proto/Host).
func (s *Service) PublicOrigin(r *http.Request) string {
	if s != nil && s.publicAPIURL != "" {
		return s.publicAPIURL
	}
	return RequestOrigin(r)
}

// WebAppOrigin resolves the user-facing web app origin that hosts
// /oauth/authorize. Falls back to PublicOrigin for single-origin deployments.
func (s *Service) WebAppOrigin(r *http.Request) string {
	if s != nil && s.appURL != "" {
		return s.appURL
	}
	return s.PublicOrigin(r)
}

// RequestOrigin derives "scheme://host" from an incoming HTTP request.
func RequestOrigin(r *http.Request) string {
	if r == nil {
		return ""
	}
	proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	if proto != "http" && proto != "https" {
		if r.TLS != nil {
			proto = "https"
		} else {
			proto = "http"
		}
	}
	host := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Host"), ",")[0])
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		return ""
	}
	return proto + "://" + host
}

// ProtectedResourceMetadataURL builds the RFC 9728 metadata URL for a given
// public MCP endpoint request path (e.g. /w/acme/mcp).
func ProtectedResourceMetadataURL(publicOrigin, reqPath string) string {
	origin := strings.TrimRight(strings.TrimSpace(publicOrigin), "/")
	p := normalizeMCPPath(reqPath)
	if origin == "" {
		return "/.well-known/oauth-protected-resource" + p
	}
	return origin + "/.well-known/oauth-protected-resource" + p
}

func normalizeMCPPath(reqPath string) string {
	p := strings.TrimSpace(reqPath)
	if p == "" || p == "/" {
		return "/mcp"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return "/mcp"
	}
	return p
}

// HandleProtectedResourceMetadata serves RFC 9728 Protected Resource Metadata
// at /.well-known/oauth-protected-resource and its path-scoped variants.
func (s *Service) HandleProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	origin := s.PublicOrigin(r)
	resourcePath := normalizeMCPPath(strings.TrimPrefix(r.URL.Path, "/.well-known/oauth-protected-resource"))
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 origin + resourcePath,
		"authorization_servers":    []string{origin},
		"scopes_supported":         []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite},
		"bearer_methods_supported": []string{"header"},
	})
}

// HandleAuthorizationServerMetadata serves RFC 8414 Authorization Server
// Metadata (and OIDC discovery fallback) at
// /.well-known/oauth-authorization-server.
func (s *Service) HandleAuthorizationServerMetadata(w http.ResponseWriter, r *http.Request) {
	issuer := s.PublicOrigin(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         issuer,
		"authorization_endpoint":                         issuer + "/oauth/authorize",
		"token_endpoint":                                 issuer + "/oauth/token",
		"registration_endpoint":                          issuer + "/oauth/register",
		"revocation_endpoint":                            issuer + "/oauth/revoke",
		"response_types_supported":                       []string{"code"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{"none", "client_secret_post", "client_secret_basic"},
		"scopes_supported":                               []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite},
		"authorization_response_iss_parameter_supported": true,
	})
}

// HandleAuthorizeRedirect handles GET /oauth/authorize on the API origin and
// forwards the browser to the web app's /oauth/authorize consent page with all
// OAuth query parameters intact. Advertising authorization_endpoint on the same
// origin as issuer keeps split-origin deployments (e.g. api.multica.ai +
// multica.ai) compatible with strict OAuth 2.1 clients such as Codex.
func (s *Service) HandleAuthorizeRedirect(w http.ResponseWriter, r *http.Request) {
	webOrigin := s.WebAppOrigin(r)
	issuer := s.PublicOrigin(r)
	if webOrigin == "" || strings.EqualFold(webOrigin, issuer) {
		writeJSONError(w, http.StatusNotFound, "oauth authorize page is served by the web app")
		return
	}
	target := webOrigin + "/oauth/authorize"
	if r.URL.RawQuery != "" {
		target += "?" + r.URL.RawQuery
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, target, http.StatusFound)
}

type dcrRequest struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	ClientURI               string   `json:"client_uri"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
}

// HandleRegister implements RFC 7591 Dynamic Client Registration at
// POST /oauth/register. IP rate limiting is applied on the router via
// middleware.RateLimit with trustedProxies.
func (s *Service) HandleRegister(w http.ResponseWriter, r *http.Request) {
	if s.queries == nil {
		writeOAuthError(w, http.StatusServiceUnavailable, "server_error", "oauth store unavailable")
		return
	}

	var req dcrRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", err.Error())
		return
	}

	redirectURIs, err := validateRedirectURIs(req.RedirectURIs)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_redirect_uri", err.Error())
		return
	}

	authMethod := strings.TrimSpace(req.TokenEndpointAuthMethod)
	if authMethod == "" {
		authMethod = "none"
	}
	switch authMethod {
	case "none", "client_secret_post", "client_secret_basic":
	default:
		writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported token_endpoint_auth_method")
		return
	}

	clientURI := strings.TrimSpace(req.ClientURI)
	if clientURI != "" {
		if u, err := url.Parse(clientURI); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			writeOAuthError(w, http.StatusBadRequest, "invalid_client_metadata", "client_uri must be a valid http(s) URL")
			return
		}
	}

	clientName := sanitizeClientName(req.ClientName, redirectURIs[0])

	clientID, err := randomPrefixedToken(ClientIDPrefix, 16)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to generate client_id")
		return
	}

	var clientSecret string
	var secretHash pgtype.Text
	if authMethod != "none" {
		clientSecret, err = randomPrefixedToken(ClientSecretPrefix, 32)
		if err != nil {
			writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to generate client_secret")
			return
		}
		secretHash = pgtype.Text{String: auth.HashToken(clientSecret), Valid: true}
	}

	urisJSON, err := json.Marshal(redirectURIs)
	if err != nil {
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to encode redirect_uris")
		return
	}

	row, err := s.queries.CreateMCPOAuthClient(r.Context(), db.CreateMCPOAuthClientParams{
		ClientID:                clientID,
		ClientSecretHash:        secretHash,
		ClientName:              clientName,
		RedirectUris:            urisJSON,
		TokenEndpointAuthMethod: authMethod,
		ClientUri:               clientURI,
	})
	if err != nil {
		slog.ErrorContext(r.Context(), "mcpoauth: create client failed", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to register client")
		return
	}

	resp := map[string]any{
		"client_id":                  row.ClientID,
		"client_name":                row.ClientName,
		"redirect_uris":              redirectURIs,
		"token_endpoint_auth_method": row.TokenEndpointAuthMethod,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"client_id_issued_at":        row.CreatedAt.Time.Unix(),
	}
	if clientSecret != "" {
		resp["client_secret"] = clientSecret
		resp["client_secret_expires_at"] = 0
	}
	if row.ClientUri != "" {
		resp["client_uri"] = row.ClientUri
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusCreated, resp)
}

// HandleGetClientInfo returns validated client metadata for the authenticated
// Web authorization confirmation page (/oauth/authorize).
// GET /api/oauth/mcp/client?client_id=...&redirect_uri=...&resource=...&scope=...
func (s *Service) HandleGetClientInfo(w http.ResponseWriter, r *http.Request) {
	if s.queries == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "oauth store unavailable")
		return
	}
	if pat, ok := middleware.PersonalAccessTokenFromContext(r.Context()); ok && pat.WorkspaceID != "" {
		writeJSONError(w, http.StatusForbidden, "workspace-scoped tokens cannot access MCP OAuth management")
		return
	}
	clientID := strings.TrimSpace(r.URL.Query().Get("client_id"))
	redirectURI := strings.TrimSpace(r.URL.Query().Get("redirect_uri"))
	resource := strings.TrimSpace(r.URL.Query().Get("resource"))
	scopeParam := strings.TrimSpace(r.URL.Query().Get("scope"))

	if clientID == "" || redirectURI == "" {
		writeJSONError(w, http.StatusBadRequest, "client_id and redirect_uri are required")
		return
	}

	client, err := s.queries.GetMCPOAuthClient(r.Context(), clientID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSONError(w, http.StatusNotFound, "unknown OAuth client")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed to load OAuth client")
		return
	}

	if !requireClientRedirectURI(w, r, client, redirectURI) {
		return
	}

	lockedSlug, err := s.validateAndExtractResourceSlug(r, resource)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	requestedScopes := parseRequestedScopes(scopeParam)

	writeJSON(w, http.StatusOK, map[string]any{
		"client_id":             client.ClientID,
		"client_name":           client.ClientName,
		"client_uri":            client.ClientUri,
		"redirect_uri":          redirectURI,
		"redirect_host":         formatRedirectHost(redirectURI),
		"locked_workspace_slug": lockedSlug,
		"requested_scopes":      requestedScopes,
	})
}

type authorizeDecisionRequest struct {
	ClientID            string `json:"client_id"`
	RedirectURI         string `json:"redirect_uri"`
	CodeChallenge       string `json:"code_challenge"`
	CodeChallengeMethod string `json:"code_challenge_method"`
	State               string `json:"state"`
	WorkspaceID         string `json:"workspace_id"`
	Access              string `json:"access"` // "rw" | "ro"
	Resource            string `json:"resource"`
}

// HandleAuthorize approves an OAuth 2.1 authorization request from a signed-in
// human browser session and returns the redirect URL carrying a single-use
// authorization code.
// POST /api/oauth/mcp/authorize
func (s *Service) HandleAuthorize(w http.ResponseWriter, r *http.Request) {
	if s.queries == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "oauth store unavailable")
		return
	}
	// Interactive OAuth consent must come from a signed-in user session,
	// never from a personal access token (prevents workspace-bound PAT
	// cross-workspace escalation and programmatic OAuth minting).
	if middleware.IsPersonalAccessToken(r.Context()) {
		writeJSONError(w, http.StatusForbidden, "personal access tokens cannot authorize OAuth clients; use an interactive session")
		return
	}
	userIDStr := strings.TrimSpace(r.Header.Get("X-User-ID"))
	userUUID, err := parseUUID(userIDStr)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	var req authorizeDecisionRequest
	if err := decodeJSONBody(r, &req); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	req.ClientID = strings.TrimSpace(req.ClientID)
	req.RedirectURI = strings.TrimSpace(req.RedirectURI)
	req.CodeChallenge = strings.TrimSpace(req.CodeChallenge)
	req.CodeChallengeMethod = strings.TrimSpace(req.CodeChallengeMethod)
	req.WorkspaceID = strings.TrimSpace(req.WorkspaceID)
	req.Access = strings.TrimSpace(req.Access)
	req.Resource = strings.TrimSpace(req.Resource)

	if req.ClientID == "" || req.RedirectURI == "" {
		writeJSONError(w, http.StatusBadRequest, "client_id and redirect_uri are required")
		return
	}
	if req.CodeChallengeMethod != "S256" {
		writeJSONError(w, http.StatusBadRequest, "PKCE code_challenge_method must be S256")
		return
	}
	if !isValidPKCEChallenge(req.CodeChallenge) {
		writeJSONError(w, http.StatusBadRequest, "invalid PKCE code_challenge")
		return
	}

	client, err := s.queries.GetMCPOAuthClient(r.Context(), req.ClientID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSONError(w, http.StatusNotFound, "unknown OAuth client")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed to load OAuth client")
		return
	}
	if !requireClientRedirectURI(w, r, client, req.RedirectURI) {
		return
	}

	lockedSlug, err := s.validateAndExtractResourceSlug(r, req.Resource)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	wsUUID, err := parseUUID(req.WorkspaceID)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "valid workspace_id is required")
		return
	}

	member, err := s.queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      userUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSONError(w, http.StatusForbidden, "you are not a member of the selected workspace")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed to verify workspace membership")
		return
	}
	if member.Role == "guest" {
		writeJSONError(w, http.StatusForbidden, "guests cannot authorize MCP clients")
		return
	}

	ws, err := s.queries.GetWorkspace(r.Context(), wsUUID)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "workspace not found")
		return
	}
	if lockedSlug != "" && !strings.EqualFold(ws.Slug, lockedSlug) {
		writeJSONError(w, http.StatusBadRequest, "selected workspace does not match the requested MCP endpoint")
		return
	}

	var scopes []string
	switch req.Access {
	case "ro":
		scopes = []string{auth.PATScopeMCPRead}
	case "rw", "":
		scopes = []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}
	default:
		writeJSONError(w, http.StatusBadRequest, "access must be 'rw' or 'ro'")
		return
	}

	rawCode, err := randomPrefixedToken(AuthCodePrefix, 32)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to generate authorization code")
		return
	}

	normResource := normalizeResource(req.Resource)
	_, err = s.queries.CreateMCPOAuthAuthCode(r.Context(), db.CreateMCPOAuthAuthCodeParams{
		CodeHash:      auth.HashToken(rawCode),
		ClientID:      client.ClientID,
		UserID:        userUUID,
		WorkspaceID:   wsUUID,
		Scopes:        scopes,
		RedirectUri:   req.RedirectURI,
		CodeChallenge: req.CodeChallenge,
		Resource:      normResource,
		ExpiresAt:     pgtype.Timestamptz{Time: time.Now().UTC().Add(authCodeTTL), Valid: true},
	})
	if err != nil {
		slog.ErrorContext(r.Context(), "mcpoauth: persist auth code failed", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to issue authorization code")
		return
	}

	redirectTo, err := buildCallbackRedirectURL(req.RedirectURI, rawCode, req.State, s.PublicOrigin(r))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid redirect_uri")
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"redirect_to": redirectTo,
	})
}

// HandleToken implements POST /oauth/token for authorization_code and
// refresh_token grant types with PKCE S256 and refresh token rotation + reuse
// detection.
func (s *Service) HandleToken(w http.ResponseWriter, r *http.Request) {
	if s.queries == nil {
		writeOAuthError(w, http.StatusServiceUnavailable, "server_error", "oauth store unavailable")
		return
	}
	params, err := parseOAuthFormOrJSON(r)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	grantType := params["grant_type"]
	switch grantType {
	case "authorization_code":
		s.handleAuthCodeGrant(w, r, params)
	case "refresh_token":
		s.handleRefreshTokenGrant(w, r, params)
	default:
		writeOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "supported grant_types are authorization_code and refresh_token")
	}
}

func (s *Service) handleAuthCodeGrant(w http.ResponseWriter, r *http.Request, params map[string]string) {
	code := params["code"]
	redirectURI := params["redirect_uri"]
	codeVerifier := params["code_verifier"]
	resource := normalizeResource(params["resource"])

	if code == "" || redirectURI == "" || codeVerifier == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "code, redirect_uri, and code_verifier are required")
		return
	}

	clientID, clientSecret := extractClientCredentials(r, params)
	if clientID == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_client", "client_id is required")
		return
	}

	client, ok := s.authenticateClient(w, r.Context(), clientID, clientSecret)
	if !ok {
		return
	}

	consumed, err := s.queries.ConsumeMCPOAuthAuthCode(r.Context(), auth.HashToken(code))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "authorization code is invalid, expired, or already used")
			return
		}
		slog.ErrorContext(r.Context(), "mcpoauth: consume auth code failed", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to validate authorization code")
		return
	}

	if consumed.ClientID != client.ClientID || consumed.RedirectUri != redirectURI {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "authorization code does not match client_id or redirect_uri")
		return
	}
	if consumed.Resource != "" && resource != "" && consumed.Resource != resource {
		writeOAuthError(w, http.StatusBadRequest, "invalid_target", "resource parameter does not match authorized resource")
		return
	}
	if !verifyPKCES256(codeVerifier, consumed.CodeChallenge) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "PKCE code_verifier verification failed")
		return
	}

	effectiveResource := consumed.Resource
	if effectiveResource == "" && resource != "" {
		if _, err := s.validateAndExtractResourceSlug(r, resource); err != nil {
			writeOAuthError(w, http.StatusBadRequest, "invalid_target", err.Error())
			return
		}
		effectiveResource = resource
	}

	accessToken, refreshToken, err := s.issueInitialGrantAndTokens(r.Context(), client, consumed, effectiveResource)
	if err != nil {
		slog.ErrorContext(r.Context(), "mcpoauth: issue grant failed", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to issue tokens")
		return
	}

	go func(cid string) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = s.queries.TouchMCPOAuthClientLastUsed(ctx, cid)
		_ = s.queries.DeleteExpiredMCPOAuthAuthCodes(ctx)
	}(client.ClientID)

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  accessToken,
		"token_type":    "Bearer",
		"expires_in":    int(accessTokenTTL.Seconds()),
		"refresh_token": refreshToken,
		"scope":         strings.Join(consumed.Scopes, " "),
	})
}

func (s *Service) handleRefreshTokenGrant(w http.ResponseWriter, r *http.Request, params map[string]string) {
	rawRefresh := params["refresh_token"]
	if rawRefresh == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "refresh_token is required")
		return
	}

	clientID, clientSecret := extractClientCredentials(r, params)

	row, err := s.queries.GetMCPOAuthTokenByHash(r.Context(), auth.HashToken(rawRefresh))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "invalid refresh_token")
			return
		}
		slog.ErrorContext(r.Context(), "mcpoauth: lookup refresh token failed", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to verify refresh_token")
		return
	}

	if row.TokenType != "refresh" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "token is not a refresh token")
		return
	}

	if clientID == "" {
		clientID = row.ClientID
	}
	if clientID != row.ClientID {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "refresh_token does not belong to client_id")
		return
	}
	if _, ok := s.authenticateClient(w, r.Context(), clientID, clientSecret); !ok {
		return
	}

	// Reuse detection: any presentation of an already-rotated or revoked refresh
	// token immediately revokes the entire grant family.
	if row.RotatedAt.Valid || row.RevokedAt.Valid || row.GrantRevokedAt.Valid {
		slog.WarnContext(r.Context(), "mcpoauth: refresh token reuse detected; revoking grant",
			"grant_id", util.UUIDToString(row.GrantID),
			"client_id", row.ClientID,
		)
		if s.revokeGrantFamily(r.Context(), row.GrantID) {
			s.auditGrantRevoked(r.Context(), row.GrantID, securityaudit.ActorSystem, "refresh_token_reuse")
		}
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "refresh_token has been revoked or rotated")
		return
	}

	if !row.ExpiresAt.Valid || time.Now().UTC().After(row.ExpiresAt.Time) {
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "refresh_token has expired")
		return
	}

	if reqResource := normalizeResource(params["resource"]); reqResource != "" && row.Resource != "" && reqResource != row.Resource {
		writeOAuthError(w, http.StatusBadRequest, "invalid_target", "resource parameter does not match authorized resource")
		return
	}

	// Verify user is still an active non-guest member of the workspace before refreshing.
	member, err := s.queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      row.UserID,
		WorkspaceID: row.WorkspaceID,
	})
	if err != nil || member.Role == "guest" {
		if s.revokeGrantFamily(r.Context(), row.GrantID) {
			s.auditGrantRevoked(r.Context(), row.GrantID, securityaudit.ActorSystem, "workspace_access_lost")
		}
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "workspace access is no longer valid")
		return
	}

	newAccess, newRefresh, reuseDetected, err := s.rotateRefreshToken(r.Context(), row)
	if reuseDetected {
		slog.WarnContext(r.Context(), "mcpoauth: concurrent refresh token replay detected; revoking grant",
			"grant_id", util.UUIDToString(row.GrantID),
			"client_id", row.ClientID,
		)
		if s.revokeGrantFamily(r.Context(), row.GrantID) {
			s.auditGrantRevoked(r.Context(), row.GrantID, securityaudit.ActorSystem, "refresh_token_reuse")
		}
		writeOAuthError(w, http.StatusBadRequest, "invalid_grant", "refresh_token has already been rotated")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "mcpoauth: rotate refresh token failed", "error", err)
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to rotate refresh token")
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  newAccess,
		"token_type":    "Bearer",
		"expires_in":    int(accessTokenTTL.Seconds()),
		"refresh_token": newRefresh,
		"scope":         strings.Join(row.Scopes, " "),
	})
}

// HandleRevoke implements RFC 7009 OAuth 2.0 Token Revocation at
// POST /oauth/revoke. Always returns 200 OK for unknown tokens per RFC 7009 §2.2.
func (s *Service) HandleRevoke(w http.ResponseWriter, r *http.Request) {
	if s.queries == nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	params, err := parseOAuthFormOrJSON(r)
	if err != nil {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	token := params["token"]
	if token == "" {
		writeOAuthError(w, http.StatusBadRequest, "invalid_request", "token is required")
		return
	}

	hash := auth.HashToken(token)
	row, err := s.queries.GetMCPOAuthTokenByHash(r.Context(), hash)
	if err != nil {
		// Per RFC 7009 §2.2, unknown/invalid tokens return 200 OK.
		w.WriteHeader(http.StatusOK)
		return
	}

	clientID, clientSecret := extractClientCredentials(r, params)
	if clientID != "" && clientID != row.ClientID {
		writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "client_id mismatch")
		return
	}
	if clientID != "" {
		if _, ok := s.authenticateClient(w, r.Context(), clientID, clientSecret); !ok {
			return
		}
	}

	if row.TokenType == "refresh" {
		if s.revokeGrantFamily(r.Context(), row.GrantID) {
			s.auditGrantRevoked(r.Context(), row.GrantID, securityaudit.ActorMember, "client_revocation")
		}
	} else {
		_, _ = s.queries.RevokeMCPOAuthTokenByHash(r.Context(), hash)
	}
	w.WriteHeader(http.StatusOK)
}

// HandleListGrants returns active OAuth 2.1 MCP grants for the signed-in user.
// GET /api/oauth/mcp/grants
func (s *Service) HandleListGrants(w http.ResponseWriter, r *http.Request) {
	if s.queries == nil {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	if pat, ok := middleware.PersonalAccessTokenFromContext(r.Context()); ok && pat.WorkspaceID != "" {
		writeJSONError(w, http.StatusForbidden, "workspace-scoped tokens cannot list MCP OAuth connections")
		return
	}
	userUUID, err := parseUUID(r.Header.Get("X-User-ID"))
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	rows, err := s.queries.ListActiveMCPOAuthGrantsByUser(r.Context(), userUUID)
	if err != nil {
		slog.ErrorContext(r.Context(), "mcpoauth: list grants failed", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to load connected OAuth clients")
		return
	}

	out := make([]map[string]any, 0, len(rows))
	for _, g := range rows {
		var lastUsed any
		if g.LastUsedAt.Valid {
			lastUsed = g.LastUsedAt.Time.UTC().Format(time.RFC3339)
		}
		scopes := g.Scopes
		if scopes == nil {
			scopes = []string{}
		}
		out = append(out, map[string]any{
			"id":             util.UUIDToString(g.ID),
			"client_id":      g.ClientID,
			"client_name":    g.ClientName,
			"workspace_id":   util.UUIDToString(g.WorkspaceID),
			"workspace_name": g.WorkspaceName,
			"workspace_slug": g.WorkspaceSlug,
			"scopes":         scopes,
			"last_used_at":   lastUsed,
			"created_at":     g.CreatedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// HandleRevokeGrant revokes a user's OAuth 2.1 grant and all tokens issued
// under it. DELETE /api/oauth/mcp/grants/{id}
func (s *Service) HandleRevokeGrant(w http.ResponseWriter, r *http.Request) {
	if s.queries == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "oauth store unavailable")
		return
	}
	if pat, ok := middleware.PersonalAccessTokenFromContext(r.Context()); ok && pat.WorkspaceID != "" {
		writeJSONError(w, http.StatusForbidden, "workspace-scoped tokens cannot revoke MCP OAuth connections")
		return
	}
	userUUID, err := parseUUID(r.Header.Get("X-User-ID"))
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	grantUUID, err := parseUUID(chi.URLParam(r, "id"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid grant id")
		return
	}

	revokedID, err := s.queries.RevokeMCPOAuthGrantByUser(r.Context(), db.RevokeMCPOAuthGrantByUserParams{
		ID:     grantUUID,
		UserID: userUUID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeJSONError(w, http.StatusNotFound, "OAuth connection not found")
			return
		}
		slog.ErrorContext(r.Context(), "mcpoauth: revoke grant failed", "error", err)
		writeJSONError(w, http.StatusInternalServerError, "failed to revoke OAuth connection")
		return
	}

	if err := s.queries.RevokeMCPOAuthTokensByGrant(r.Context(), revokedID); err != nil {
		slog.ErrorContext(r.Context(), "mcpoauth: revoke tokens by grant failed", "grant_id", util.UUIDToString(revokedID), "error", err)
	}
	s.auditGrantRevoked(r.Context(), revokedID, "", "user_revocation")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) issueInitialGrantAndTokens(ctx context.Context, client db.McpOauthClient, code db.McpOauthAuthCode, resource string) (string, string, error) {
	accessToken, err := randomPrefixedToken(AccessTokenPrefix, 32)
	if err != nil {
		return "", "", err
	}
	refreshToken, err := randomPrefixedToken(RefreshTokenPrefix, 32)
	if err != nil {
		return "", "", err
	}

	now := time.Now().UTC()
	runInTx := func(q *db.Queries) error {
		grant, err := q.CreateMCPOAuthGrant(ctx, db.CreateMCPOAuthGrantParams{
			UserID:      code.UserID,
			WorkspaceID: code.WorkspaceID,
			ClientID:    client.ClientID,
			ClientName:  client.ClientName,
			Scopes:      code.Scopes,
			Resource:    resource,
		})
		if err != nil {
			return err
		}
		// The grant and its audit row commit together. The token request is
		// made by the client, so the consenting user is named explicitly.
		if err := securityaudit.Record(ctx, q, grantAuditEvent(securityaudit.ActionMCPOAuthGranted, grant, securityaudit.ActorMember, "")); err != nil {
			return err
		}
		if _, err := q.CreateMCPOAuthToken(ctx, db.CreateMCPOAuthTokenParams{
			GrantID:     grant.ID,
			UserID:      code.UserID,
			WorkspaceID: code.WorkspaceID,
			TokenHash:   auth.HashToken(accessToken),
			TokenPrefix: tokenPrefix(accessToken),
			TokenType:   "access",
			ExpiresAt:   pgtype.Timestamptz{Time: now.Add(accessTokenTTL), Valid: true},
		}); err != nil {
			return err
		}
		if _, err := q.CreateMCPOAuthToken(ctx, db.CreateMCPOAuthTokenParams{
			GrantID:     grant.ID,
			UserID:      code.UserID,
			WorkspaceID: code.WorkspaceID,
			TokenHash:   auth.HashToken(refreshToken),
			TokenPrefix: tokenPrefix(refreshToken),
			TokenType:   "refresh",
			ExpiresAt:   pgtype.Timestamptz{Time: now.Add(refreshTokenTTL), Valid: true},
		}); err != nil {
			return err
		}
		return nil
	}

	if s.pool != nil {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return "", "", err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := runInTx(s.queries.WithTx(tx)); err != nil {
			return "", "", err
		}
		if err := tx.Commit(ctx); err != nil {
			return "", "", err
		}
	} else {
		if err := runInTx(s.queries); err != nil {
			return "", "", err
		}
	}
	return accessToken, refreshToken, nil
}

func (s *Service) rotateRefreshToken(ctx context.Context, row db.GetMCPOAuthTokenByHashRow) (string, string, bool, error) {
	newAccess, err := randomPrefixedToken(AccessTokenPrefix, 32)
	if err != nil {
		return "", "", false, err
	}
	newRefresh, err := randomPrefixedToken(RefreshTokenPrefix, 32)
	if err != nil {
		return "", "", false, err
	}

	now := time.Now().UTC()
	var reuseDetected bool
	run := func(q *db.Queries) error {
		if _, err := q.MarkMCPOAuthRefreshTokenRotated(ctx, row.ID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				reuseDetected = true
				return nil
			}
			return err
		}
		if _, err := q.CreateMCPOAuthToken(ctx, db.CreateMCPOAuthTokenParams{
			GrantID:     row.GrantID,
			UserID:      row.UserID,
			WorkspaceID: row.WorkspaceID,
			TokenHash:   auth.HashToken(newAccess),
			TokenPrefix: tokenPrefix(newAccess),
			TokenType:   "access",
			ExpiresAt:   pgtype.Timestamptz{Time: now.Add(accessTokenTTL), Valid: true},
		}); err != nil {
			return err
		}
		if _, err := q.CreateMCPOAuthToken(ctx, db.CreateMCPOAuthTokenParams{
			GrantID:     row.GrantID,
			UserID:      row.UserID,
			WorkspaceID: row.WorkspaceID,
			TokenHash:   auth.HashToken(newRefresh),
			TokenPrefix: tokenPrefix(newRefresh),
			TokenType:   "refresh",
			ExpiresAt:   pgtype.Timestamptz{Time: now.Add(refreshTokenTTL), Valid: true},
		}); err != nil {
			return err
		}
		return nil
	}

	if s.pool != nil {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return "", "", false, err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := run(s.queries.WithTx(tx)); err != nil {
			return "", "", false, err
		}
		if reuseDetected {
			return "", "", true, nil
		}
		if err := tx.Commit(ctx); err != nil {
			return "", "", false, err
		}
	} else {
		if err := run(s.queries); err != nil {
			return "", "", false, err
		}
		if reuseDetected {
			return "", "", true, nil
		}
	}
	return newAccess, newRefresh, false, nil
}

// revokeGrantFamily revokes a grant and every token issued under it. It
// reports whether the grant was still active, so a grant revoked twice is
// audited once.
func (s *Service) revokeGrantFamily(ctx context.Context, grantID pgtype.UUID) bool {
	if s.queries == nil || !grantID.Valid {
		return false
	}
	active := false
	if g, err := s.queries.GetMCPOAuthGrantByID(ctx, grantID); err == nil {
		active = !g.RevokedAt.Valid
	}
	_ = s.queries.RevokeMCPOAuthGrantByID(ctx, grantID)
	_ = s.queries.RevokeMCPOAuthTokensByGrant(ctx, grantID)
	return active
}

// auditGrantRevoked records the revocation of grantID. actorType "" means
// the authenticated requester revoked it; ActorMember attributes it to the
// grant's user (a client revoking on their behalf); ActorSystem marks an
// automatic revocation.
func (s *Service) auditGrantRevoked(ctx context.Context, grantID pgtype.UUID, actorType, reason string) {
	grant, err := s.queries.GetMCPOAuthGrantByID(ctx, grantID)
	if err != nil {
		securityaudit.RecordBestEffort(ctx, s.queries, securityaudit.Event{
			ActorType:  actorType,
			Action:     securityaudit.ActionMCPOAuthRevoked,
			TargetType: "mcp_oauth_grant",
			TargetID:   util.UUIDToString(grantID),
			Details:    map[string]any{"reason": reason},
		})
		return
	}
	securityaudit.RecordBestEffort(ctx, s.queries, grantAuditEvent(securityaudit.ActionMCPOAuthRevoked, grant, actorType, reason))
}

// grantAuditEvent describes an MCP OAuth grant for the audit trail: client,
// scopes and a grant ID prefix, never a token. Grants are workspace-bound.
func grantAuditEvent(action string, grant db.McpOauthGrant, actorType, reason string) securityaudit.Event {
	grantID := util.UUIDToString(grant.ID)
	details := map[string]any{
		"client_id":       grant.ClientID,
		"client_name":     grant.ClientName,
		"scopes":          grant.Scopes,
		"grant_id_prefix": grantIDPrefix(grantID),
	}
	if reason != "" {
		details["reason"] = reason
	}
	ev := securityaudit.Event{
		WorkspaceID: util.UUIDToString(grant.WorkspaceID),
		ActorType:   actorType,
		Action:      action,
		TargetType:  "mcp_oauth_grant",
		TargetID:    grantID,
		TargetLabel: grant.ClientName,
		Details:     details,
	}
	if actorType == securityaudit.ActorMember {
		ev.ActorID = util.UUIDToString(grant.UserID)
	}
	return ev
}

func grantIDPrefix(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func (s *Service) authenticateClient(w http.ResponseWriter, ctx context.Context, clientID, clientSecret string) (db.McpOauthClient, bool) {
	client, err := s.queries.GetMCPOAuthClient(ctx, clientID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "unknown client_id")
			return db.McpOauthClient{}, false
		}
		writeOAuthError(w, http.StatusInternalServerError, "server_error", "failed to load client")
		return db.McpOauthClient{}, false
	}

	if client.TokenEndpointAuthMethod != "none" {
		if clientSecret == "" || !client.ClientSecretHash.Valid {
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "client_secret is required")
			return db.McpOauthClient{}, false
		}
		got := auth.HashToken(clientSecret)
		if subtle.ConstantTimeCompare([]byte(got), []byte(client.ClientSecretHash.String)) != 1 {
			writeOAuthError(w, http.StatusUnauthorized, "invalid_client", "invalid client_secret")
			return db.McpOauthClient{}, false
		}
	}
	return client, true
}

func (s *Service) validateAndExtractResourceSlug(r *http.Request, rawResource string) (string, error) {
	if strings.TrimSpace(rawResource) == "" {
		return "", nil
	}
	u, err := url.Parse(strings.TrimSpace(rawResource))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("invalid resource URL")
	}

	// Ensure the resource targets one of our known origins when configured.
	allowedOrigins := make([]string, 0, 3)
	if pub := s.PublicOrigin(r); pub != "" {
		allowedOrigins = append(allowedOrigins, strings.ToLower(pub))
	}
	if app := s.WebAppOrigin(r); app != "" {
		allowedOrigins = append(allowedOrigins, strings.ToLower(app))
	}
	if reqOrig := RequestOrigin(r); reqOrig != "" {
		allowedOrigins = append(allowedOrigins, strings.ToLower(reqOrig))
	}
	resOrigin := strings.ToLower(u.Scheme + "://" + u.Host)
	originOK := len(allowedOrigins) == 0
	for _, allowed := range allowedOrigins {
		if resOrigin == allowed {
			originOK = true
			break
		}
	}
	if !originOK {
		return "", errors.New("resource origin does not match this Multica server")
	}

	p := strings.TrimRight(u.Path, "/")
	if p == "/mcp" || p == "/api/mcp" {
		return "", nil
	}
	for _, prefix := range []string{"/w/", "/api/w/"} {
		if strings.HasPrefix(p, prefix) && strings.HasSuffix(p, "/mcp") {
			slug := strings.TrimSuffix(strings.TrimPrefix(p, prefix), "/mcp")
			if slug != "" && !strings.Contains(slug, "/") {
				return slug, nil
			}
		}
	}
	return "", errors.New("resource must point to /mcp or /w/{slug}/mcp")
}

// --- Pure helpers ---

func validateRedirectURIs(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, errors.New("redirect_uris must contain at least one URI")
	}
	if len(raw) > maxRedirectURIs {
		return nil, fmt.Errorf("redirect_uris cannot exceed %d entries", maxRedirectURIs)
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			return nil, errors.New("redirect_uris contains an empty URI")
		}
		if err := validateSingleRedirectURI(trimmed); err != nil {
			return nil, err
		}
		if _, dup := seen[trimmed]; !dup {
			seen[trimmed] = struct{}{}
			out = append(out, trimmed)
		}
	}
	return out, nil
}

// nonPublicRedirectPrefixes covers non-global IPv4/IPv6 ranges that Go's
// netip.Addr predicates do not reject on their own (RFC 1122 "this network",
// RFC 6598 CGNAT, and IPv6 transition ranges that can embed private/link-local
// IPv4 destinations).
var nonPublicRedirectPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2002::/16"),
}

func isForbiddenHTTPSRedirectAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() {
		return false
	}
	if addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() || !addr.IsGlobalUnicast() {
		return true
	}
	for _, prefix := range nonPublicRedirectPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

var errForbiddenHTTPSRedirectIP = errors.New("https redirect_uri targets a disallowed IP address")

// Use the non-transitional UTS #46 options from the URL Standard's
// non-strict domain-to-ASCII step. Only classify the host this way;
// registration and OAuth matching must keep the original URI.
var redirectIDNA = idna.New(
	idna.MapForLookup(),
	idna.Transitional(false),
	idna.StrictDomainName(false),
	idna.CheckHyphens(false),
	idna.CheckJoiners(true),
	idna.BidiRule(),
)

// Bound work before converting internationalized names to ASCII.
const maxRedirectHostBytes = 1024

func validateHTTPSRedirectHost(host string) error {
	if len(host) > maxRedirectHostBytes {
		return errors.New("https redirect_uri host is too long")
	}
	// Parse IP literals first so IPv6 and its zone stay intact.
	if addr, err := netip.ParseAddr(host); err == nil {
		if isForbiddenHTTPSRedirectAddr(addr) {
			return errForbiddenHTTPSRedirectIP
		}
		return nil
	}
	if !isASCII(host) {
		ascii, err := redirectIDNA.ToASCII(host)
		if err != nil || ascii == "" {
			return errors.New("https redirect_uri has an invalid host")
		}
		host = ascii
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if !hostEndsInIPv4Number(host) {
		return nil
	}
	// Numeric hosts must resolve unambiguously to dotted-decimal IPv4.
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.Is4() {
		return errors.New("https redirect_uri IP addresses must use dotted-decimal notation")
	}
	if isForbiddenHTTPSRedirectAddr(addr) {
		return errForbiddenHTTPSRedirectIP
	}
	return nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// hostEndsInIPv4Number implements the WHATWG URL "ends in a number" check: a
// host whose last label is all digits or a 0x-prefixed hex number is parsed by
// browsers as an IPv4 address rather than a domain name.
func hostEndsInIPv4Number(host string) bool {
	parts := strings.Split(host, ".")
	if parts[len(parts)-1] == "" {
		if len(parts) == 1 {
			return false
		}
		parts = parts[:len(parts)-1]
	}
	last := parts[len(parts)-1]
	if last == "" {
		return false
	}
	if isAllASCII(last, "0123456789") {
		return true
	}
	if strings.HasPrefix(last, "0x") {
		return isAllASCII(last[2:], "0123456789abcdef")
	}
	return false
}

func isAllASCII(s, allowed string) bool {
	for i := 0; i < len(s); i++ {
		if !strings.ContainsRune(allowed, rune(s[i])) {
			return false
		}
	}
	return true
}

func validateSingleRedirectURI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid redirect_uri %q", raw)
	}
	if strings.Contains(raw, "#") {
		return errors.New("redirect_uri must not contain a fragment")
	}
	if u.User != nil {
		return errors.New("redirect_uri must not contain userinfo")
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		host := u.Hostname()
		if host == "" {
			return errors.New("https redirect_uri must have a host")
		}
		return validateHTTPSRedirectHost(host)
	case "http":
		host := strings.ToLower(u.Hostname())
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			return nil
		}
		return errors.New("http redirect_uri is only allowed for loopback hosts (localhost, 127.0.0.1, [::1])")
	default:
		if err := validateCustomRedirectScheme(u, scheme); err != nil {
			return err
		}
		return nil
	}
}

// validateCustomRedirectScheme validates RFC 8252 §7.1 private-use custom URI
// schemes for native/desktop MCP clients. Schemes must follow RFC 3986 §3.1,
// be at least 2 characters (excluding single-letter drive prefixes like "c:"),
// not appear in deniedRedirectSchemes, omit userinfo, and carry a non-empty
// host, path, or opaque target.
func validateCustomRedirectScheme(u *url.URL, scheme string) error {
	if len(scheme) < 2 || len(scheme) > 64 {
		return fmt.Errorf("unsupported redirect_uri scheme %q", u.Scheme)
	}
	if deniedRedirectSchemes[scheme] {
		return fmt.Errorf("unsupported redirect_uri scheme %q", u.Scheme)
	}
	if !(scheme[0] >= 'a' && scheme[0] <= 'z') {
		return fmt.Errorf("unsupported redirect_uri scheme %q", u.Scheme)
	}
	for i := 1; i < len(scheme); i++ {
		c := scheme[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.') {
			return fmt.Errorf("unsupported redirect_uri scheme %q", u.Scheme)
		}
	}
	if u.User != nil {
		return errors.New("redirect_uri must not contain userinfo")
	}
	if strings.TrimSpace(u.Host) == "" && strings.TrimSpace(u.Path) == "" && strings.TrimSpace(u.Opaque) == "" {
		return errors.New("custom scheme redirect_uri must include a host or path")
	}
	return nil
}

// Recheck the selected callback at both consent and approval. Never rewrite
// it or substitute a different registered URI on the client's behalf.
func requireClientRedirectURI(w http.ResponseWriter, r *http.Request, client db.McpOauthClient, candidate string) bool {
	var uris []string
	registered := json.Unmarshal(client.RedirectUris, &uris) == nil && slices.Contains(uris, candidate)
	if validateSingleRedirectURI(candidate) != nil {
		// Identify affected registrations without logging callback contents
		// or revealing whether an invalid URI was registered to the caller.
		if registered {
			slog.WarnContext(r.Context(), "mcpoauth: registered callback no longer supported", "client_id", client.ClientID)
		}
		msg := "This callback URL is unsupported."
		if strings.Contains(candidate, "#") {
			msg = "Callback URLs cannot contain a fragment, even a trailing #."
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"code":  "unsupported_redirect_uri",
			"error": msg + " Update your MCP client and reconnect. For custom clients, use another valid registered redirect_uri or register a new client.",
		})
		return false
	}
	if !registered {
		writeJSONError(w, http.StatusBadRequest, "redirect_uri is not allowed for this client")
		return false
	}
	return true
}

func sanitizeClientName(name, firstRedirectURI string) string {
	cleaned := strings.TrimSpace(name)
	if cleaned == "" {
		if u, err := url.Parse(firstRedirectURI); err == nil {
			if u.Scheme == "http" || u.Scheme == "https" {
				cleaned = u.Host
			} else if u.Scheme != "" {
				cleaned = strings.ToUpper(u.Scheme[:1]) + u.Scheme[1:]
			}
		}
	}
	if cleaned == "" {
		cleaned = "MCP Client"
	}
	runes := []rune(cleaned)
	if len(runes) > maxClientNameLen {
		cleaned = string(runes[:maxClientNameLen])
	}
	return cleaned
}

func formatRedirectHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	if u.Host != "" {
		return u.Scheme + "://" + u.Host + u.Path
	}
	if u.Opaque != "" {
		return u.Scheme + ":" + u.Opaque
	}
	return u.Scheme + ":" + u.Path
}

func parseRequestedScopes(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}
	}
	fields := strings.Fields(raw)
	hasRead := false
	hasWrite := false
	for _, f := range fields {
		switch strings.ToLower(strings.TrimSpace(f)) {
		case auth.PATScopeMCPRead, "read":
			hasRead = true
		case auth.PATScopeMCPWrite, "write":
			hasWrite = true
		}
	}
	if hasWrite {
		return []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}
	}
	if hasRead {
		return []string{auth.PATScopeMCPRead}
	}
	return []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}
}

func isValidPKCEChallenge(s string) bool {
	if len(s) < 43 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func verifyPKCES256(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 || !isValidPKCEChallenge(challenge) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) == 1
}

func buildCallbackRedirectURL(redirectURI, code, state, issuer string) (string, error) {
	u, err := url.Parse(redirectURI)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("code", code)
	if state != "" {
		q.Set("state", state)
	}
	if issuer != "" {
		q.Set("iss", issuer)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func normalizeResource(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return strings.TrimRight(trimmed, "/")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.Fragment = ""
	return u.String()
}

func randomPrefixedToken(prefix string, numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func tokenPrefix(raw string) string {
	if len(raw) <= 12 {
		return raw
	}
	return raw[:12]
}

func parseUUID(raw string) (pgtype.UUID, error) {
	var u pgtype.UUID
	if err := u.Scan(strings.TrimSpace(raw)); err != nil || !u.Valid {
		return pgtype.UUID{}, errors.New("invalid uuid")
	}
	return u, nil
}

func extractClientCredentials(r *http.Request, params map[string]string) (string, string) {
	if u, p, ok := r.BasicAuth(); ok && u != "" {
		return u, p
	}
	return params["client_id"], params["client_secret"]
}

func parseOAuthFormOrJSON(r *http.Request) (map[string]string, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return nil, errors.New("failed to read request body")
	}
	if len(body) > maxBodyBytes {
		return nil, errors.New("request body too large")
	}
	out := make(map[string]string)
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "application/json") {
		var raw map[string]any
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, errors.New("invalid JSON request body")
		}
		for k, v := range raw {
			if s, ok := v.(string); ok {
				out[k] = strings.TrimSpace(s)
			}
		}
		return out, nil
	}
	vals, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, errors.New("invalid form-encoded request body")
	}
	for k, v := range vals {
		if len(v) > 0 {
			out[k] = strings.TrimSpace(v[0])
		}
	}
	return out, nil
}

func decodeJSONBody(r *http.Request, dst any) error {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return errors.New("failed to read request body")
	}
	if len(body) > maxBodyBytes {
		return errors.New("request body too large")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return errors.New("invalid JSON payload")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeOAuthError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	writeJSON(w, status, map[string]string{
		"error":             code,
		"error_description": description,
	})
}

// PublicCORS adds permissive CORS headers for public OAuth discovery,
// registration, token, and revocation endpoints so browser-based MCP clients
// (e.g. Claude.ai / MCP Inspector) can complete the standard OAuth 2.1 flow.
func PublicCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, MCP-Protocol-Version")
		w.Header().Set("Access-Control-Expose-Headers", "WWW-Authenticate")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
