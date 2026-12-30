package middleware

import (
	"context"
	"net/http"
	"net/netip"
	"sync"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
)

type requestMetaContextKey struct{}
type principalContextKey struct{}

// RequestMeta is what the server itself knows about a request: where it came
// from and, once an auth middleware has run, which credential made it. Only
// server code writes it, so audit records and logs can rely on it in a way
// they cannot rely on client-sent headers.
//
// It is stored in the context as a pointer by RequestMetadata, the outermost
// middleware, so the request logger can read the principal that an inner
// auth middleware recorded after the handler returns.
type RequestMeta struct {
	// ClientIP is the caller's address, resolved through trusted proxies.
	ClientIP netip.Addr
	// PeerIP is the TCP peer that connected to this server.
	PeerIP netip.Addr

	mu        sync.Mutex
	principal Principal
	hasAuth   bool
}

// Principal returns the credential recorded for this request, if any.
func (m *RequestMeta) Principal() (Principal, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.principal, m.hasAuth
}

func (m *RequestMeta) setPrincipal(p Principal) {
	m.mu.Lock()
	m.principal = p
	m.hasAuth = true
	m.mu.Unlock()
}

// RequestMetadata resolves the client address once per request so every
// consumer (rate limiters, webhooks, request logs, audit records) agrees on
// it, and gives the request a server-generated request ID.
func RequestMetadata(trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		withID := ServerRequestID(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			client, peer := ResolveClientIP(r, trusted)
			meta := &RequestMeta{ClientIP: client, PeerIP: peer}
			withID.ServeHTTP(w, r.WithContext(WithRequestMeta(r.Context(), meta)))
		})
	}
}

// ServerRequestID assigns a request ID the server generated. A client-sent
// X-Request-Id is dropped: the ID ends up in logs and audit records, which
// must not carry a value the caller chose.
func ServerRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del(chimw.RequestIDHeader)
		id := uuid.NewString()
		w.Header().Set(chimw.RequestIDHeader, id)
		ctx := context.WithValue(r.Context(), chimw.RequestIDKey, id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// WithRequestMeta attaches meta to ctx. Used by RequestMetadata and by tests.
func WithRequestMeta(ctx context.Context, meta *RequestMeta) context.Context {
	return context.WithValue(ctx, requestMetaContextKey{}, meta)
}

// RequestMetaFromContext returns the metadata RequestMetadata attached, or
// nil when the request did not pass through it.
func RequestMetaFromContext(ctx context.Context) *RequestMeta {
	meta, _ := ctx.Value(requestMetaContextKey{}).(*RequestMeta)
	return meta
}

// ClientIPFromContext returns the caller's resolved address, or the zero
// Addr when it is unknown (no RequestMetadata, or an in-process request).
func ClientIPFromContext(ctx context.Context) netip.Addr {
	if meta := RequestMetaFromContext(ctx); meta != nil {
		return meta.ClientIP
	}
	return netip.Addr{}
}

// PeerIPFromContext returns the TCP peer address, or the zero Addr.
func PeerIPFromContext(ctx context.Context) netip.Addr {
	if meta := RequestMetaFromContext(ctx); meta != nil {
		return meta.PeerIP
	}
	return netip.Addr{}
}

// CredentialType names the kind of credential that authenticated a request.
type CredentialType string

const (
	// CredentialSessionCookie is a login session sent as the browser cookie.
	CredentialSessionCookie CredentialType = "session_cookie"
	// CredentialSessionBearer is a login session JWT sent as a bearer token
	// (CLI and Desktop logins).
	CredentialSessionBearer CredentialType = "session_bearer"
	// CredentialPAT is a mul_ personal access token.
	CredentialPAT CredentialType = "pat"
	// CredentialMCPOAuth is a moa_ MCP OAuth access token.
	CredentialMCPOAuth CredentialType = "mcp_oauth"
	// CredentialTaskToken is a mat_ agent task token.
	CredentialTaskToken CredentialType = "task_token"
	// CredentialDaemonToken is an mdt_ daemon token.
	CredentialDaemonToken CredentialType = "daemon_token"
)

// Principal records which credential authenticated a request. Auth
// middlewares set it; nothing else may. CredentialRef identifies the
// credential without being usable as one: a token prefix, a token or grant
// ID, never the token itself.
type Principal struct {
	CredentialType CredentialType
	CredentialRef  string
	UserID         string
	AgentID        string
	TaskID         string
	DaemonID       string
	// Client is the server-stamped issuance channel of a session JWT
	// (auth.SessionClient*), empty for other credentials and older sessions.
	Client string
}

// WithPrincipal records p for the request: on the context for handlers below
// this point, and on the request metadata for the request logger above it.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	if meta := RequestMetaFromContext(ctx); meta != nil {
		meta.setPrincipal(p)
	}
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext returns the credential that authenticated the request.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}
