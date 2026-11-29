package middleware

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/multica-ai/multica/server/internal/auth"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Daemon context keys.
type daemonContextKey int

const (
	ctxKeyDaemonWorkspaceID daemonContextKey = iota
	ctxKeyDaemonID
	ctxKeyDaemonAuthPath
	ctxKeyDaemonTokenHash
	ctxKeyDaemonTokenOwnerID
)

// Daemon auth path labels exposed via context for slow-log attribution.
const (
	DaemonAuthPathDaemonToken = "daemon_token"
	DaemonAuthPathPAT         = "pat"
	DaemonAuthPathCloudPAT    = "cloud_pat"
	DaemonAuthPathJWT         = "jwt"
	// DaemonAuthPathWorkspaceToken is a workspace token (mwt_): a user
	// credential like "pat", confined to one workspace.
	DaemonAuthPathWorkspaceToken = "workspace_token"
)

// DaemonWorkspaceIDFromContext returns the workspace ID set by DaemonAuth middleware.
func DaemonWorkspaceIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(ctxKeyDaemonWorkspaceID).(string)
	return id
}

// DaemonIDFromContext returns the daemon ID set by DaemonAuth middleware.
func DaemonIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(ctxKeyDaemonID).(string)
	return id
}

// DaemonAuthPathFromContext returns which token kind authenticated this
// request — "daemon_token", "pat", "workspace_token", "cloud_pat", or "jwt" —
// for telemetry.
// Empty when the request did not pass through DaemonAuth.
func DaemonAuthPathFromContext(ctx context.Context) string {
	p, _ := ctx.Value(ctxKeyDaemonAuthPath).(string)
	return p
}

// WithDaemonContext returns a new context with the daemon workspace ID and daemon ID set.
// This is used by tests to simulate daemon token authentication.
// DaemonTokenHashFromContext returns the hash of the mdt_ token that
// authenticated the request, or "" for any other auth path. Checks that must
// re-validate the exact credential (e.g. Qoder revocation) read it from here
// rather than the Authorization header, so they also work for requests that
// are replayed in-process from a WebSocket connection (MUL-8154).
func DaemonTokenHashFromContext(ctx context.Context) string {
	h, _ := ctx.Value(ctxKeyDaemonTokenHash).(string)
	return h
}

// DaemonTokenOwnerIDFromContext returns the runtime owner the authenticating
// mdt_ token is bound to, or "" when it is unbound (Qoder-managed) or the
// request did not use a daemon token (MUL-8154).
func DaemonTokenOwnerIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(ctxKeyDaemonTokenOwnerID).(string)
	return id
}

// WithDaemonTokenOwnerID attaches the token's owner binding; the WS RPC
// bridge uses it to replay a connection's credential in-process.
func WithDaemonTokenOwnerID(ctx context.Context, ownerID string) context.Context {
	if ownerID == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxKeyDaemonTokenOwnerID, ownerID)
}

// WithDaemonTokenHash attaches the authenticating mdt_ token hash. The WS
// RPC bridge uses it to carry the connection's credential into the
// synthetic request it hands to the HTTP handler.
func WithDaemonTokenHash(ctx context.Context, tokenHash string) context.Context {
	if tokenHash == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxKeyDaemonTokenHash, tokenHash)
}

func WithDaemonContext(ctx context.Context, workspaceID, daemonID string) context.Context {
	ctx = context.WithValue(ctx, ctxKeyDaemonWorkspaceID, workspaceID)
	ctx = context.WithValue(ctx, ctxKeyDaemonID, daemonID)
	ctx = context.WithValue(ctx, ctxKeyDaemonAuthPath, DaemonAuthPathDaemonToken)
	return ctx
}

// DaemonAuth validates daemon auth tokens (mdt_ prefix) or falls back to
// JWT/PAT validation for backward compatibility with daemons that
// authenticate via user tokens.
//
// Both caches are optional. When non-nil:
//   - daemonCache short-circuits the daemon_token DB lookup on the mdt_ path
//   - patCache short-circuits the PAT DB lookup AND the last_used_at update
//     on the mul_ fallback path. This is the same cache shared with the
//     regular Auth middleware, so a single hot PAT used by both human CLI
//     and a daemon converges on one DB round-trip per AuthCacheTTL window.
//
// cloudPAT is optional; when non-nil, tokens with the mcn_ prefix are
// validated by calling the Multica Cloud Fleet service (X-User-ID gets the
// returned owner_id). When nil, mcn_ tokens are rejected at the prefix
// branch — same fail-closed contract as the regular Auth middleware.
//
// Cache misses fall back to the original DB-backed behavior.
func DaemonAuth(queries *db.Queries, patCache *auth.PATCache, daemonCache *auth.DaemonTokenCache, cloudPAT *auth.CloudPATVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// X-Actor-Source is server-set only — strip any
			// client-supplied value before any branch can re-stamp
			// it. This mirrors what Auth middleware does (see auth.go
			// "X-Actor-Source is server-set only..." comment) and
			// keeps the contract uniform across both middlewares: a
			// downstream guard like handler.RequireHumanActor can
			// trust this header regardless of which auth path the
			// request arrived on.
			r.Header.Del("X-Actor-Source")

			// Agent identity is server-set too: strip any client-supplied
			// value here as well, so a handler reached through the daemon
			// chain gets the same guarantee as one reached through Auth.
			// The daemon's own endpoints take task ids in the request body,
			// never these headers (MUL-3428, #4313).
			r.Header.Del("X-Agent-ID")
			r.Header.Del("X-Task-ID")

			// The user identity is server-set too. Every user-credential
			// branch below stamps it, but the mdt_ branch does not, so a
			// client value would otherwise reach handlers that read it as
			// the caller (requestUserID).
			r.Header.Del("X-User-ID")

			authHeader := r.Header.Get("Authorization")
			if authHeader == "" {
				slog.Debug("daemon_auth: missing authorization header", "path", r.URL.Path)
				writeError(w, http.StatusUnauthorized, "missing authorization header")
				return
			}

			tokenString := strings.TrimPrefix(authHeader, "Bearer ")
			if tokenString == authHeader {
				slog.Debug("daemon_auth: invalid format", "path", r.URL.Path)
				writeError(w, http.StatusUnauthorized, "invalid authorization format")
				return
			}

			// Daemon token: "mdt_" prefix.
			if strings.HasPrefix(tokenString, "mdt_") {
				hash := auth.HashToken(tokenString)

				if id, ok := daemonCache.Get(r.Context(), hash); ok {
					if rejectDeniedDaemonTokenOwner(w, r, id.OwnerID) {
						return
					}
					ctx := context.WithValue(r.Context(), ctxKeyDaemonWorkspaceID, id.WorkspaceID)
					ctx = context.WithValue(ctx, ctxKeyDaemonID, id.DaemonID)
					ctx = context.WithValue(ctx, ctxKeyDaemonAuthPath, DaemonAuthPathDaemonToken)
					ctx = context.WithValue(ctx, ctxKeyDaemonTokenHash, hash)
					ctx = WithDaemonTokenOwnerID(ctx, id.OwnerID)
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}

				if queries == nil {
					writeError(w, http.StatusUnauthorized, "invalid daemon token")
					return
				}
				dt, err := queries.GetDaemonTokenByHash(r.Context(), hash)
				if err != nil {
					slog.Warn("daemon_auth: invalid daemon token", "path", r.URL.Path, "error", err)
					writeError(w, http.StatusUnauthorized, "invalid daemon token")
					return
				}

				identity := auth.DaemonTokenIdentity{
					WorkspaceID: uuidToString(dt.WorkspaceID),
					DaemonID:    dt.DaemonID,
				}
				cacheable := true
				if dt.OwnerID.Valid {
					identity.OwnerID = uuidToString(dt.OwnerID)
				} else if !strings.HasPrefix(dt.DaemonID, "qoder-managed-") {
					// Pre-588 Remote MCP token: recover its issuing owner
					// from the task_token minted in the same claim
					// transaction. Unresolvable tokens stay unbound and are
					// refused by the runtime binding check, as before.
					owner, err := legacyDaemonTokenOwner(r.Context(), queries, dt)
					if err != nil {
						// Fail closed for this request, but don't cache the
						// unbound identity on a transient DB error.
						slog.Warn("daemon_auth: legacy daemon token owner lookup failed", "path", r.URL.Path, "error", err)
						cacheable = false
					}
					identity.OwnerID = owner
				}
				// daemon_token.expires_at is NOT NULL; pgtype Valid is true
				// in normal operation, but defend against zero just in case.
				var expiresAt time.Time
				if dt.ExpiresAt.Valid {
					expiresAt = dt.ExpiresAt.Time
				}
				if cacheable {
					daemonCache.Set(r.Context(), hash, identity, auth.TTLForExpiry(time.Now(), expiresAt))
				}
				if rejectDeniedDaemonTokenOwner(w, r, identity.OwnerID) {
					return
				}

				ctx := context.WithValue(r.Context(), ctxKeyDaemonWorkspaceID, identity.WorkspaceID)
				ctx = context.WithValue(ctx, ctxKeyDaemonID, identity.DaemonID)
				ctx = context.WithValue(ctx, ctxKeyDaemonAuthPath, DaemonAuthPathDaemonToken)
				ctx = context.WithValue(ctx, ctxKeyDaemonTokenHash, hash)
				ctx = WithDaemonTokenOwnerID(ctx, identity.OwnerID)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// Cloud Node PAT: "mcn_" prefix. Mirrors the mcn_ branch
			// in Auth — Multica Cloud Fleet is authoritative, we only
			// surface the resolved owner_id as X-User-ID for the
			// downstream daemon handlers (which then check workspace
			// membership the usual way). Same fail-closed semantics:
			// no Fleet URL configured → 401, Fleet unreachable → 503.
			// We additionally require the owner_id to map to a real
			// local user — see the Auth comment for the rationale.
			if strings.HasPrefix(tokenString, auth.CloudPATPrefix) {
				if cloudPAT == nil {
					slog.Warn("daemon_auth: mcn_ token presented but cloud verifier not configured", "path", r.URL.Path)
					writeError(w, http.StatusUnauthorized, "invalid token")
					return
				}
				identity, err := cloudPAT.Verify(r.Context(), tokenString, ownerLookupFor(queries))
				if err != nil {
					if errors.Is(err, auth.ErrCloudPATInvalid) {
						slog.Warn("daemon_auth: cloud rejected mcn_ token", "path", r.URL.Path, "error", err)
						writeError(w, http.StatusUnauthorized, "invalid token")
						return
					}
					slog.Warn("daemon_auth: cloud pat verify unavailable", "path", r.URL.Path, "error", err)
					writeError(w, http.StatusServiceUnavailable, "cloud pat verifier unavailable")
					return
				}
				if rejectDeniedUser(w, r, identity.OwnerID, "", DaemonAuthPathCloudPAT) {
					return
				}
				r.Header.Set("X-User-ID", identity.OwnerID)
				// Mirror the regular Auth middleware: tag the auth
				// path so any downstream guard (handler.
				// RequireHumanActor and friends) can recognize this
				// request as a machine credential rather than a
				// human PAT. Daemon routes don't currently use these
				// guards, but keeping the stamp uniform with Auth
				// avoids a future surprise where an endpoint moved
				// or shared between the two middlewares would behave
				// differently depending on which one routed it.
				r.Header.Set("X-Actor-Source", "cloud_pat")
				ctx := context.WithValue(r.Context(), ctxKeyDaemonAuthPath, DaemonAuthPathCloudPAT)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// Workspace token ("mwt_" prefix): a user credential confined to
			// one workspace, so a daemon started with it serves that
			// workspace only. Resolved exactly as in Auth; the daemon
			// handlers then authorize it as its owner, and
			// requireDaemonWorkspaceAccess holds it to the bound workspace.
			if strings.HasPrefix(tokenString, auth.WorkspaceTokenPrefix) {
				identity, err := resolveWorkspaceToken(r.Context(), queries, patCache, tokenString)
				if err != nil {
					if r.Context().Err() == context.Canceled && errors.Is(err, context.Canceled) {
						w.WriteHeader(StatusClientClosedRequest)
						return
					}
					slog.Warn("daemon_auth: invalid workspace token", "path", r.URL.Path, "error", err)
					writeError(w, http.StatusUnauthorized, "invalid token")
					return
				}
				if rejectDeniedUser(w, r, identity.UserID, "", DaemonAuthPathWorkspaceToken) {
					return
				}
				if checkBoundWorkspaceTarget(w, r, queries, boundWorkspaceToken, identity.WorkspaceID) {
					return
				}
				r.Header.Set("X-User-ID", identity.UserID)
				r.Header.Set("X-Workspace-ID", identity.WorkspaceID)
				ctx := WithWorkspaceToken(r.Context(), identity.WorkspaceID)
				ctx = context.WithValue(ctx, ctxKeyDaemonAuthPath, DaemonAuthPathWorkspaceToken)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// Fallback: PAT tokens ("mul_" prefix).
			if strings.HasPrefix(tokenString, "mul_") {
				hash := auth.HashToken(tokenString)

				if userID, ok := patCache.Get(r.Context(), hash); ok {
					if rejectDeniedUser(w, r, userID, "", DaemonAuthPathPAT) {
						return
					}
					r.Header.Set("X-User-ID", userID)
					ctx := context.WithValue(r.Context(), ctxKeyDaemonAuthPath, DaemonAuthPathPAT)
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}

				if queries == nil {
					writeError(w, http.StatusUnauthorized, "invalid token")
					return
				}
				pat, err := queries.GetPersonalAccessTokenByHash(r.Context(), hash)
				if err != nil {
					if r.Context().Err() == context.Canceled && errors.Is(err, context.Canceled) {
						w.WriteHeader(StatusClientClosedRequest)
						return
					}
					slog.Warn("daemon_auth: invalid PAT", "path", r.URL.Path, "error", err)
					writeError(w, http.StatusUnauthorized, "invalid token")
					return
				}

				userID := uuidToString(pat.UserID)
				if rejectDeniedUser(w, r, userID, "", DaemonAuthPathPAT) {
					return
				}
				r.Header.Set("X-User-ID", userID)

				var expiresAt time.Time
				if pat.ExpiresAt.Valid {
					expiresAt = pat.ExpiresAt.Time
				}
				patCache.Set(r.Context(), hash, userID, auth.TTLForExpiry(time.Now(), expiresAt))

				// Cache miss = first request in this TTL window. Refresh
				// last_used_at; subsequent hits skip the write entirely.
				go queries.UpdatePersonalAccessTokenLastUsed(context.Background(), pat.ID)

				ctx := context.WithValue(r.Context(), ctxKeyDaemonAuthPath, DaemonAuthPathPAT)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}

			// Fallback: JWT tokens.
			token, err := jwt.Parse(tokenString, func(token *jwt.Token) (any, error) {
				if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
					return nil, jwt.ErrSignatureInvalid
				}
				return auth.JWTSecret(), nil
			})
			if err != nil || !token.Valid {
				slog.Warn("daemon_auth: invalid token", "path", r.URL.Path, "error", err)
				writeError(w, http.StatusUnauthorized, "invalid token")
				return
			}

			claims, ok := token.Claims.(jwt.MapClaims)
			if !ok {
				writeError(w, http.StatusUnauthorized, "invalid claims")
				return
			}
			sub, ok := claims["sub"].(string)
			if !ok || strings.TrimSpace(sub) == "" {
				writeError(w, http.StatusUnauthorized, "invalid claims")
				return
			}
			email, _ := claims["email"].(string)
			if rejectDeniedUser(w, r, sub, email, DaemonAuthPathJWT) {
				return
			}
			r.Header.Set("X-User-ID", sub)
			ctx := context.WithValue(r.Context(), ctxKeyDaemonAuthPath, DaemonAuthPathJWT)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// rejectDeniedDaemonTokenOwner applies the user gates to the human a daemon
// token was issued for. Ownerless tokens (managed runtimes, unresolved legacy
// tokens) carry no user identity and are refused by the runtime binding check
// instead.
func rejectDeniedDaemonTokenOwner(w http.ResponseWriter, r *http.Request, ownerID string) bool {
	if ownerID == "" {
		return false
	}
	return rejectDeniedUser(w, r, ownerID, "", DaemonAuthPathDaemonToken)
}

// legacyDaemonTokenOwner recovers the issuing runtime owner of a daemon token
// minted before migration 588 added daemon_token.owner_id (MUL-8198).
//
// Through v0.6.5 the only daemon tokens were per-task Remote MCP credentials,
// inserted by FinalizeTaskClaim in the same transaction as the task's
// task_token. Both rows therefore share created_at, and task_token.user_id is
// the runtime owner that claim was authorized for. The owner is returned only
// when exactly one live task_token on a runtime of the token's daemon
// matches; anything else returns "" so the token stays unbound and is refused
// by the runtime binding check. The result goes through the same owner
// comparison as a token bound at mint time, so a daemon_id re-registered by
// another member is still out of reach.
//
// Compatibility shim for tokens issued before the 0.7.0 upgrade; those expire
// within 24h, so it can be removed one release later.
func legacyDaemonTokenOwner(ctx context.Context, queries *db.Queries, dt db.DaemonToken) (string, error) {
	if !dt.CreatedAt.Valid {
		return "", nil
	}
	owners, err := queries.ListLegacyDaemonTokenOwners(ctx, db.ListLegacyDaemonTokenOwnersParams{
		WorkspaceID: dt.WorkspaceID,
		CreatedAt:   dt.CreatedAt,
		DaemonID:    dt.DaemonID,
	})
	if err != nil {
		return "", err
	}
	if len(owners) != 1 || !owners[0].Valid {
		return "", nil
	}
	return uuidToString(owners[0]), nil
}
