package securityaudit

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// AccountScope is the workspace_id security_seen_ip uses for account-level
// sightings (sign-ins), which belong to no workspace.
const AccountScope = "00000000-0000-0000-0000-000000000000"

const (
	seenCacheTTL     = time.Hour
	seenCacheMaxSize = 100_000
)

// Observer remembers which addresses each user has used, per workspace and
// for sign-ins, and records auth.new_ip the first time a member reaches a
// workspace from an address that is new for them there.
//
// A small in-process cache keeps steady traffic from touching the database:
// only the first request per (user, scope, address) per hour reaches it.
type Observer struct {
	q   *db.Queries
	now func() time.Time

	mu   sync.Mutex
	seen map[string]time.Time
}

// NewObserver returns an Observer that writes through q.
func NewObserver(q *db.Queries) *Observer {
	return &Observer{q: q, now: time.Now, seen: make(map[string]time.Time)}
}

// Sighting is the outcome of observing an address.
type Sighting struct {
	// First is true when the address had never been seen for this user in
	// this scope.
	First bool
	// New is true when First is set and the user already had an address in
	// the scope that is more than 24 hours old, so the sighting is worth
	// flagging. A user's first day after rollout never counts as new.
	New bool
}

// Observe records that userID used addr in scope (a workspace ID or
// AccountScope).
func (o *Observer) Observe(ctx context.Context, userID, scope string, addr netip.Addr) (Sighting, error) {
	key := IPKey(addr)
	if o == nil || key == "" || userID == "" || scope == "" {
		return Sighting{}, nil
	}
	cacheKey := userID + "|" + scope + "|" + key
	if o.cached(cacheKey) {
		return Sighting{}, nil
	}
	user, ws := uuidOrNull(userID), uuidOrNull(scope)
	if !user.Valid || !ws.Valid {
		return Sighting{}, nil
	}
	inserted, err := o.q.UpsertSecuritySeenIP(ctx, db.UpsertSecuritySeenIPParams{UserID: user, WorkspaceID: ws, IpKey: key})
	if err != nil && !isNoRows(err) {
		return Sighting{}, err
	}
	o.remember(cacheKey)
	if !inserted {
		return Sighting{}, nil
	}
	established, err := o.q.HasEstablishedSecuritySeenIP(ctx, db.HasEstablishedSecuritySeenIPParams{UserID: user, WorkspaceID: ws, IpKey: key})
	if err != nil {
		return Sighting{First: true}, err
	}
	return Sighting{First: true, New: established}, nil
}

func (o *Observer) cached(key string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	at, ok := o.seen[key]
	return ok && o.now().Sub(at) < seenCacheTTL
}

func (o *Observer) remember(key string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.seen) >= seenCacheMaxSize {
		// Dropping the whole cache is cheap and bounded; the database stays
		// the source of truth and the next hour refills what is in use.
		o.seen = make(map[string]time.Time)
	}
	o.seen[key] = o.now()
}

// WorkspaceAccessHook is installed with middleware.WithWorkspaceAccessHook. It
// observes members acting with their own credentials (sessions, personal
// access tokens, MCP OAuth); agent task and daemon traffic is attributed to
// runtimes instead.
func (o *Observer) WorkspaceAccessHook() middleware.WorkspaceAccessHook {
	return func(ctx context.Context, userID, workspaceID string) {
		p, ok := middleware.PrincipalFromContext(ctx)
		if !ok || !isHumanCredential(p.CredentialType) {
			return
		}
		addr := middleware.ClientIPFromContext(ctx)
		s, err := o.Observe(ctx, userID, workspaceID, addr)
		if err != nil {
			slog.WarnContext(ctx, "security audit: observe workspace access failed", "error", err)
			return
		}
		if !s.New {
			return
		}
		RecordBestEffort(ctx, o.q, Event{
			WorkspaceID: workspaceID,
			Action:      ActionNewIP,
			TargetType:  "ip",
			TargetID:    IPKey(addr),
			Details:     map[string]any{"ip_key": IPKey(addr)},
		})
	}
}

func isHumanCredential(t middleware.CredentialType) bool {
	switch t {
	case middleware.CredentialSessionCookie, middleware.CredentialSessionBearer,
		middleware.CredentialPAT, middleware.CredentialMCPOAuth:
		return true
	}
	return false
}

// DeniedRecorder records http.denied for 401 and 403 responses, at most once
// per minute per actor (or per address for anonymous callers), so a client
// stuck on an expired session cannot flood the trail.
type DeniedRecorder struct {
	q   *db.Queries
	now func() time.Time

	mu   sync.Mutex
	last map[string]time.Time
}

// NewDeniedRecorder returns a DeniedRecorder that writes through q.
func NewDeniedRecorder(q *db.Queries) *DeniedRecorder {
	return &DeniedRecorder{q: q, now: time.Now, last: make(map[string]time.Time)}
}

const deniedInterval = time.Minute

// Middleware wraps next and records refused requests. It must sit inside
// middleware.RequestMetadata so the principal recorded by an inner auth
// middleware is visible after next returns.
func (d *DeniedRecorder) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if sw.status != http.StatusUnauthorized && sw.status != http.StatusForbidden {
			return
		}
		d.record(r, sw.status)
	})
}

func (d *DeniedRecorder) record(r *http.Request, status int) {
	// This runs outside the router's panic recovery: an audit failure must
	// never take the response down with it.
	defer func() {
		if p := recover(); p != nil {
			slog.Error("security audit: recording a refused request panicked", "panic", p)
		}
	}()
	ctx, ev, key := deniedEvent(r, status)
	if !d.allow(key) {
		return
	}
	RecordBestEffort(ctx, d.q, ev)
}

// deniedEvent builds the http.denied row for a refused request, the context
// to record it with, and the rate-limit key of its caller.
func deniedEvent(r *http.Request, status int) (context.Context, Event, string) {
	ctx := r.Context()
	meta := middleware.RequestMetaFromContext(ctx)
	var userID string
	var principal middleware.Principal
	var hasPrincipal bool
	if meta != nil {
		principal, hasPrincipal = meta.Principal()
	}
	if hasPrincipal {
		userID = principal.UserID
		if principal.CredentialType == middleware.CredentialTaskToken && principal.AgentID != "" {
			userID = "agent:" + principal.AgentID
		}
		// The principal lives on the metadata, not on this (outer) request's
		// context, so pass it down explicitly.
		ctx = middleware.WithPrincipal(ctx, principal)
	}
	key := userID
	if key == "" {
		key = "ip:" + IPKey(middleware.ClientIPFromContext(ctx))
	}

	ev := Event{
		Action:     ActionHTTPDenied,
		Outcome:    OutcomeDenied,
		TargetType: "route",
		TargetID:   r.Method + " " + routePattern(r),
		Details:    map[string]any{"status": status},
	}
	// Only a workspace whose membership the server verified for this request
	// gets the row. A refusal before (or without) that check stays
	// account-level: neither the X-Workspace-ID header nor the URL is proof
	// that the caller belongs to the workspace they name, and writing the
	// caller's email and address into another workspace's trail would
	// disclose them.
	if userID != "" && meta != nil {
		ev.WorkspaceID = meta.VerifiedWorkspaceID()
	}
	return ctx, ev, key
}

func (d *DeniedRecorder) allow(key string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if at, ok := d.last[key]; ok && now.Sub(at) < deniedInterval {
		return false
	}
	if len(d.last) >= seenCacheMaxSize {
		for k, at := range d.last {
			if now.Sub(at) >= deniedInterval {
				delete(d.last, k)
			}
		}
		if len(d.last) >= seenCacheMaxSize {
			d.last = make(map[string]time.Time)
		}
	}
	d.last[key] = now
	return true
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// routePattern is the matched chi route pattern, never the raw path: paths
// can carry invitation or webhook tokens.
func routePattern(r *http.Request) string {
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		if p := rctx.RoutePattern(); p != "" {
			return p
		}
	}
	return "unmatched"
}
