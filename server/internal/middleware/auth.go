package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func uuidToString(u pgtype.UUID) string { return util.UUIDToString(u) }

// TouchPersonalAccessToken refreshes a PAT's last_used_at and, when the
// request has a known client address, last_used_ip, off the request path.
// Callers invoke it only on a PAT cache miss, so steady use costs no write;
// the address update itself writes only when the address changed.
func TouchPersonalAccessToken(ctx context.Context, queries *db.Queries, id pgtype.UUID) {
	addr := ClientIPFromContext(ctx)
	go func() {
		bg := context.Background()
		_ = queries.UpdatePersonalAccessTokenLastUsed(bg, id)
		if addr.IsValid() {
			a := addr.Unmap()
			_ = queries.UpdatePersonalAccessTokenLastUsedIP(bg, db.UpdatePersonalAccessTokenLastUsedIPParams{ID: id, LastUsedIp: &a})
		}
	}()
}

// rejectDeniedUser writes the response and returns true when the
// authenticated user's account has been deleted, is temporarily disabled, or
// is outside ACCESS_ALLOWED_EMAILS. email is the credential's own email claim
// when it carries one; otherwise the allowlist resolves it from userID.
func rejectDeniedUser(w http.ResponseWriter, r *http.Request, userID, email, authPath string) bool {
	if err := auth.CheckAccountNotDeleted(r.Context(), userID); err != nil {
		if errors.Is(err, auth.ErrAccountDeleted) {
			slog.Info(
				"auth: deleted account rejected",
				"path", r.URL.Path,
				"user_id", userID,
				"auth_path", authPath,
			)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(auth.AccountDeletedBody))
			return true
		}
		slog.Error("auth: account state check failed", "path", r.URL.Path, "user_id", userID, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to verify account access")
		return true
	}
	if auth.IsTemporarilyDisabledUser(userID, email) {
		slog.Warn(
			"auth: temporarily disabled user rejected",
			"path", r.URL.Path,
			"user_id", userID,
			"auth_path", authPath,
		)
		writeError(w, http.StatusForbidden, auth.TemporarilyDisabledUserError)
		return true
	}
	if err := auth.CheckUserAccess(r.Context(), userID, email); err != nil {
		if errors.Is(err, auth.ErrAccessNotAllowed) {
			slog.Warn(
				"auth: user outside access allowlist rejected",
				"path", r.URL.Path,
				"user_id", userID,
				"auth_path", authPath,
			)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(auth.AccessNotAllowedBody))
			return true
		}
		slog.Error("auth: access allowlist check failed", "path", r.URL.Path, "user_id", userID, "error", err)
		writeError(w, http.StatusServiceUnavailable, "failed to verify account access")
		return true
	}
	return false
}

// Auth middleware validates JWT tokens or Personal Access Tokens.
// Token sources (in priority order):
//  1. Authorization: Bearer <token> header (PAT or JWT)
//  2. multica_auth HttpOnly cookie (JWT) — requires valid CSRF token for state-changing requests
//
// Sets X-User-ID and X-User-Email headers on the request for downstream handlers.
//
// patCache is optional; when non-nil, PAT lookups are cached with a short
// TTL (auth.AuthCacheTTL). On cache hit the middleware skips both the DB
// SELECT and the last_used_at UPDATE — last_used_at is therefore refreshed
// at most once per TTL window per token, not per request.
//
// cfSigner is optional; when non-nil, a session renewed here also gets fresh
// CloudFront cookies. It is wired into THIS middleware rather than left to
// RefreshCloudFrontCookies because renewal is what makes the two clocks
// diverge: every route group that can renew must re-sign, and only the
// renewer knows it renewed. A group that mounts Auth without the CDN
// middleware (the plugin bridge) would otherwise slide the session forward
// while leaving the CDN policy pinned to the original login.
func Auth(queries *db.Queries, patCache *auth.PATCache, cfSigner *auth.CloudFrontSigner) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// X-Actor-Source is server-set only — any value supplied by
			// the client is untrusted and discarded before the auth
			// branches run. Only the mat_ branch below re-sets it. This
			// is what prevents a client from sending a normal mul_ PAT
			// plus a forged `X-Actor-Source: member` (or anything else)
			// to convince a downstream handler that its request came
			// from a non-task-token path.
			r.Header.Del("X-Actor-Source")

			// Agent identity is server-set for exactly the same reason,
			// and the rest of the codebase already assumes it (see
			// resolveActor, actor_guards.go, CreateIssue). Only the mat_
			// branch below re-stamps these from the token row.
			//
			// Without the strip, resolveActor's pair requirement was not a
			// boundary: BOTH ids are readable by any workspace member
			// (GET /api/issues/{id}/task-runs returns agent_id + task_id),
			// so a member could replay a live pair on their own JWT/PAT and
			// be resolved as that agent — and, since MUL-6951, act with the
			// authority of that run's originator. MUL-3428, reported and
			// fixed in #4313.
			r.Header.Del("X-Agent-ID")
			r.Header.Del("X-Task-ID")

			tokenString, fromCookie := extractToken(r)
			if tokenString == "" {
				slog.Debug("auth: no token found", "path", r.URL.Path)
				http.Error(w, `{"error":"missing authorization"}`, http.StatusUnauthorized)
				return
			}

			// Cookie-based auth requires CSRF validation for state-changing methods.
			if fromCookie && !auth.ValidateCSRF(r) {
				slog.Debug("auth: CSRF validation failed", "path", r.URL.Path)
				http.Error(w, `{"error":"CSRF validation failed"}`, http.StatusForbidden)
				return
			}

			// Agent task token: "mat_" prefix. Minted by the server at
			// task-claim time and injected by the daemon into the agent
			// process. Authoritative for actor identity — the bound
			// (user_id, agent_id, task_id, workspace_id) triple is
			// written into request headers here, OVERRIDING whatever the
			// client sent, so a downstream actor-resolver cannot be
			// tricked by a client that strips or forges X-Agent-ID /
			// X-Task-ID. Human-only endpoints (e.g. agent env
			// management) reject requests authenticated this way; see
			// `actorSourceFromRequest`. MUL-2600.
			if strings.HasPrefix(tokenString, "mat_") {
				if queries == nil {
					http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
					return
				}
				hash := auth.HashToken(tokenString)
				tt, err := queries.GetTaskTokenByHash(r.Context(), hash)
				if err != nil {
					if errors.Is(err, pgx.ErrNoRows) {
						slog.Warn("auth: invalid task token", "path", r.URL.Path, "error", err)
						http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
						return
					}
					if r.Context().Err() == context.Canceled && errors.Is(err, context.Canceled) {
						w.WriteHeader(StatusClientClosedRequest)
						return
					}
					slog.Warn("auth: task token lookup unavailable", "path", r.URL.Path, "error", err)
					http.Error(w, `{"error":"task token lookup unavailable"}`, http.StatusServiceUnavailable)
					return
				}
				userID := uuidToString(tt.UserID)
				if rejectDeniedUser(w, r, userID, "", "task_token") {
					return
				}
				boundWorkspaceID := uuidToString(tt.WorkspaceID)
				// An explicit workspace selector that disagrees with the
				// token's binding is rejected here, BEFORE the overwrite
				// below erases what the client asked for. Silently
				// swapping the target let a request for workspace B run
				// against A (GitHub #9403).
				if checkTaskTokenWorkspaceTarget(w, r, queries, boundWorkspaceID) {
					return
				}
				r.Header.Set("X-User-ID", userID)
				r.Header.Set("X-Agent-ID", uuidToString(tt.AgentID))
				r.Header.Set("X-Task-ID", uuidToString(tt.TaskID))
				r.Header.Set("X-Workspace-ID", boundWorkspaceID)
				// X-Actor-Source flags the auth path so resolveActor and
				// any owner-only handler can deny without re-querying the
				// token table. The value "task_token" is the only signal
				// this header is allowed to carry — strip anything else a
				// client tried to send.
				r.Header.Set("X-Actor-Source", "task_token")
				run := NewTaskRun(tt.UserID, tt.AgentOwnerID, tt.OriginatorUserID, tt.AccountableUserID)
				ctx := WithPrincipal(r.Context(), Principal{
					CredentialType: CredentialTaskToken,
					CredentialRef:  uuidToString(tt.TaskID),
					UserID:         userID,
					AgentID:        uuidToString(tt.AgentID),
					TaskID:         uuidToString(tt.TaskID),
				})
				next.ServeHTTP(w, r.WithContext(WithTaskRun(ctx, run)))
				return
			}

			// PAT: tokens starting with "mul_"
			if strings.HasPrefix(tokenString, "mul_") {
				patAuth, ok := resolvePAT(w, r, queries, patCache, tokenString, "pat")
				if !ok {
					return
				}
				if !auth.PATAllowsREST(patAuth.Scopes) {
					slog.Warn("auth: scoped PAT rejected on REST API", "path", r.URL.Path, "user_id", patAuth.UserID)
					writeError(w, http.StatusForbidden, "token scope does not allow REST API access")
					return
				}
				r.Header.Set("X-User-ID", patAuth.UserID)
				ctx := WithPrincipal(r.Context(), patPrincipal(patAuth))
				next.ServeHTTP(w, r.WithContext(withPersonalAccessToken(ctx, patAuth)))
				return
			}

			// JWT
			token, err := jwt.Parse(tokenString, func(token *jwt.Token) (any, error) {
				if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
					return nil, jwt.ErrSignatureInvalid
				}
				return auth.JWTSecret(), nil
			})
			if err != nil || !token.Valid {
				slog.Warn("auth: invalid token", "path", r.URL.Path, "error", err)
				http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
				return
			}

			claims, ok := token.Claims.(jwt.MapClaims)
			if !ok {
				slog.Warn("auth: invalid claims", "path", r.URL.Path)
				http.Error(w, `{"error":"invalid claims"}`, http.StatusUnauthorized)
				return
			}

			sub, ok := claims["sub"].(string)
			if !ok || strings.TrimSpace(sub) == "" {
				slog.Warn("auth: invalid claims", "path", r.URL.Path)
				http.Error(w, `{"error":"invalid claims"}`, http.StatusUnauthorized)
				return
			}
			email, _ := claims["email"].(string)
			if rejectDeniedUser(w, r, sub, email, "jwt") {
				return
			}
			r.Header.Set("X-User-ID", sub)
			if email != "" {
				r.Header.Set("X-User-Email", email)
			}

			// Sliding session: a browser that keeps using the app keeps its
			// cookie, instead of being logged out on the anniversary of its
			// login. No-op until the session drops below half its TTL
			// (MUL-7436).
			r = renewCookieSession(w, r, claims, fromCookie, cfSigner)

			next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), sessionPrincipal(claims, fromCookie))))
		})
	}
}

// sessionPrincipal describes a request authenticated by a login session JWT.
// The session is referenced by a digest of its `sid`, which groups one
// login's requests without putting a value the CSRF binding uses into logs.
func sessionPrincipal(claims jwt.MapClaims, fromCookie bool) Principal {
	sub, _ := claims["sub"].(string)
	client, _ := claims[auth.SessionClientClaim].(string)
	p := Principal{
		CredentialType: CredentialSessionBearer,
		UserID:         sub,
		Client:         client,
	}
	if fromCookie {
		p.CredentialType = CredentialSessionCookie
	}
	if sid, _ := claims["sid"].(string); sid != "" {
		sum := sha256.Sum256([]byte(sid))
		p.CredentialRef = "sid:" + hex.EncodeToString(sum[:8])
	}
	return p
}

// patPrincipal describes a request authenticated by a mul_ personal access
// token or a moa_ MCP OAuth access token. Both are referenced by their
// public prefix, the same value the token list shows.
func patPrincipal(pat PATAuth) Principal {
	p := Principal{
		CredentialType: CredentialPAT,
		CredentialRef:  pat.TokenPrefix,
		UserID:         pat.UserID,
	}
	if pat.AuthType == "oauth" {
		p.CredentialType = CredentialMCPOAuth
	}
	return p
}

// extractToken returns the bearer token and whether it came from a cookie.
// Priority: Authorization header > multica_auth cookie.
func extractToken(r *http.Request) (token string, fromCookie bool) {
	if authHeader := r.Header.Get("Authorization"); authHeader != "" {
		tokenString := strings.TrimPrefix(authHeader, "Bearer ")
		if tokenString != authHeader {
			return tokenString, false
		}
	}

	if cookie, err := r.Cookie(auth.AuthCookieName); err == nil && cookie.Value != "" {
		return cookie.Value, true
	}

	return "", false
}

// resolvePAT validates a raw mul_ Personal Access Token against patCache and
// Postgres, applies deleted/disabled/allowlist checks, and returns its verified
// authorization metadata. Writes an HTTP error and returns ok=false on failure.
func resolvePAT(w http.ResponseWriter, r *http.Request, queries *db.Queries, patCache *auth.PATCache, tokenString, authPath string) (PATAuth, bool) {
	hash := auth.HashToken(tokenString)

	if entry, ok := patCache.GetEntry(r.Context(), hash); ok {
		if rejectDeniedUser(w, r, entry.UserID, "", authPath+"_cache") {
			return PATAuth{}, false
		}
		return PATAuth{
			UserID:      entry.UserID,
			TokenID:     entry.TokenID,
			TokenName:   entry.TokenName,
			TokenPrefix: entry.TokenPrefix,
			Scopes:      entry.Scopes,
			WorkspaceID: entry.WorkspaceID,
		}, true
	}

	if queries == nil {
		http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
		return PATAuth{}, false
	}
	pat, err := queries.GetPersonalAccessTokenByHash(r.Context(), hash)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("auth: invalid PAT", "path", r.URL.Path, "error", err)
			http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
			return PATAuth{}, false
		}
		if r.Context().Err() == context.Canceled && errors.Is(err, context.Canceled) {
			w.WriteHeader(StatusClientClosedRequest)
			return PATAuth{}, false
		}
		slog.Warn("auth: PAT lookup unavailable", "path", r.URL.Path, "error", err)
		http.Error(w, `{"error":"pat lookup unavailable"}`, http.StatusServiceUnavailable)
		return PATAuth{}, false
	}

	userID := uuidToString(pat.UserID)
	if rejectDeniedUser(w, r, userID, "", authPath) {
		return PATAuth{}, false
	}

	wsID := ""
	if pat.WorkspaceID.Valid {
		wsID = uuidToString(pat.WorkspaceID)
	}
	entry := auth.CachedPAT{
		UserID:      userID,
		TokenID:     uuidToString(pat.ID),
		TokenName:   pat.Name,
		TokenPrefix: pat.TokenPrefix,
		Scopes:      pat.Scopes,
		WorkspaceID: wsID,
	}

	var expiresAt time.Time
	if pat.ExpiresAt.Valid {
		expiresAt = pat.ExpiresAt.Time
	}
	patCache.SetEntry(r.Context(), hash, entry, auth.TTLForExpiry(time.Now(), expiresAt))

	// Cache miss = TTL expired (or first use after revoke / process restart).
	// Refresh last_used_at/ip; subsequent hits within the TTL window skip this write.
	TouchPersonalAccessToken(r.Context(), queries, pat.ID)

	return PATAuth{
		UserID:      userID,
		TokenID:     entry.TokenID,
		TokenName:   pat.Name,
		TokenPrefix: pat.TokenPrefix,
		Scopes:      pat.Scopes,
		WorkspaceID: wsID,
	}, true
}

// MCPAuth authenticates external callers to the public MCP gateway (/mcp and
// /w/{slug}/mcp). It accepts Bearer OAuth 2.1 access tokens (moa_) and Personal
// Access Tokens (mul_), refusing browser cookies (no CSRF surface), JWTs, and
// mat_ agent task tokens. Every authenticated request is stamped with
// X-Actor-Source: mcp so downstream handlers always classify it as a machine
// credential and deny human-only routes.
func MCPAuth(queries *db.Queries, patCache *auth.PATCache) func(http.Handler) http.Handler {
	return MCPAuthWithPublicURL(queries, patCache, "")
}

// MCPAuthWithPublicURL is like MCPAuth but uses publicAPIURL (when non-empty)
// to emit RFC 9728 resource_metadata URLs in WWW-Authenticate challenge headers.
func MCPAuthWithPublicURL(queries *db.Queries, patCache *auth.PATCache, publicAPIURL string) func(http.Handler) http.Handler {
	trimmedPublic := strings.TrimRight(strings.TrimSpace(publicAPIURL), "/")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Del("X-Actor-Source")
			r.Header.Del("X-Agent-ID")
			r.Header.Del("X-Task-ID")
			r.Header.Del("X-User-ID")
			r.Header.Del("X-User-Email")

			wwwChallenge := func(errCode string) string {
				metaURL := mcpResourceMetadataURL(trimmedPublic, r)
				parts := []string{`Bearer realm="multica-mcp"`}
				if metaURL != "" {
					parts = append(parts, `resource_metadata="`+metaURL+`"`)
				}
				if errCode != "" {
					parts = append(parts, `error="`+errCode+`"`)
				}
				return strings.Join(parts, ", ")
			}

			authHeader := r.Header.Get("Authorization")
			tokenString, ok := strings.CutPrefix(authHeader, "Bearer ")
			tokenString = strings.TrimSpace(tokenString)
			if !ok || tokenString == "" {
				w.Header().Set("WWW-Authenticate", wwwChallenge(""))
				writeError(w, http.StatusUnauthorized, "missing bearer token")
				return
			}

			var patAuth PATAuth
			switch {
			case strings.HasPrefix(tokenString, "moa_"):
				resolved, resolvedOK := resolveMCPOAuthAccessToken(w, r, queries, tokenString, wwwChallenge("invalid_token"))
				if !resolvedOK {
					return
				}
				patAuth = resolved
			case strings.HasPrefix(tokenString, "mul_"):
				w.Header().Set("WWW-Authenticate", wwwChallenge("invalid_token"))
				resolved, resolvedOK := resolvePAT(w, r, queries, patCache, tokenString, "mcp_pat")
				if !resolvedOK {
					return
				}
				w.Header().Del("WWW-Authenticate")
				resolved.AuthType = "pat"
				patAuth = resolved
			default:
				w.Header().Set("WWW-Authenticate", wwwChallenge("invalid_token"))
				writeError(w, http.StatusUnauthorized, "MCP requires an OAuth access token (moa_) or personal access token (mul_)")
				return
			}

			if !auth.PATAllowsMCPRead(patAuth.Scopes) {
				writeError(w, http.StatusForbidden, "token scope does not allow MCP access")
				return
			}

			r.Header.Set("X-User-ID", patAuth.UserID)
			r.Header.Set("X-Actor-Source", "mcp")
			ctx := WithPrincipal(r.Context(), patPrincipal(patAuth))
			next.ServeHTTP(w, r.WithContext(withPersonalAccessToken(ctx, patAuth)))
		})
	}
}

func resolveMCPOAuthAccessToken(w http.ResponseWriter, r *http.Request, queries *db.Queries, rawToken, wwwAuthenticate string) (PATAuth, bool) {
	if queries == nil {
		w.Header().Set("WWW-Authenticate", wwwAuthenticate)
		writeError(w, http.StatusUnauthorized, "invalid or expired token")
		return PATAuth{}, false
	}
	hash := auth.HashToken(rawToken)
	row, err := queries.GetActiveMCPOAuthAccessTokenByHash(r.Context(), hash)
	if err != nil {
		w.Header().Set("WWW-Authenticate", wwwAuthenticate)
		writeError(w, http.StatusUnauthorized, "invalid or expired token")
		return PATAuth{}, false
	}
	userID := uuidToString(row.UserID)
	if rejectDeniedUser(w, r, userID, "", "mcp_oauth") {
		return PATAuth{}, false
	}
	go func(grantID pgtype.UUID) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = queries.TouchMCPOAuthGrantLastUsed(ctx, grantID)
	}(row.GrantID)

	return PATAuth{
		UserID:      userID,
		TokenPrefix: row.TokenPrefix,
		Scopes:      row.Scopes,
		WorkspaceID: uuidToString(row.WorkspaceID),
		AuthType:    "oauth",
		GrantID:     uuidToString(row.GrantID),
		ClientName:  row.ClientName,
	}, true
}

func mcpResourceMetadataURL(publicAPIURL string, r *http.Request) string {
	origin := publicAPIURL
	if origin == "" && r != nil {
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
		if host != "" {
			origin = proto + "://" + host
		}
	}
	reqPath := "/mcp"
	if r != nil && strings.TrimSpace(r.URL.Path) != "" {
		reqPath = strings.TrimRight(r.URL.Path, "/")
		if reqPath == "" {
			reqPath = "/mcp"
		}
	}
	if origin == "" {
		return "/.well-known/oauth-protected-resource" + reqPath
	}
	return origin + "/.well-known/oauth-protected-resource" + reqPath
}
