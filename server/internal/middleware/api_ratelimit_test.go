package middleware

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-redis/redis_rate/v10"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/entitlement/entitlementtest"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type apiRateLimitFixture struct {
	alice, bob     string
	ws1, ws2, ws3  string // alice is in ws1 and ws2, bob in ws1; nobody in ws3
	queries        *db.Queries
	pool           *pgxpool.Pool
	rdb            *redis.Client
	metrics        *recordedAPIRateLimitMetrics
	defaultTimeout time.Duration
}

func newAPIRateLimitFixture(t *testing.T) *apiRateLimitFixture {
	t.Helper()
	rdb := newRedisTestClient(t)
	pool := openPool(t)
	t.Cleanup(pool.Close)
	f := &apiRateLimitFixture{queries: db.New(pool), pool: pool, rdb: rdb, metrics: &recordedAPIRateLimitMetrics{}}
	f.alice = insertRateLimitUser(t, pool)
	f.bob = insertRateLimitUser(t, pool)
	f.ws1 = insertRateLimitWorkspace(t, pool, f.alice, f.bob)
	f.ws2 = insertRateLimitWorkspace(t, pool, f.alice)
	f.ws3 = insertRateLimitWorkspace(t, pool)
	return f
}

func insertRateLimitUser(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	ctx := context.Background()
	email := "ratelimit-" + uuid.NewString() + "@example.test"
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO "user" (name, email) VALUES ('Rate Limit', $1) RETURNING id`, email).Scan(&id); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), testutil.DeleteUserByID, id) })
	return id
}

func insertRateLimitWorkspace(t *testing.T, pool *pgxpool.Pool, members ...string) string {
	t.Helper()
	ctx := context.Background()
	slug := "ratelimit-" + uuid.NewString()[:8]
	var id string
	if err := pool.QueryRow(ctx,
		`INSERT INTO workspace (name, slug, description, issue_prefix) VALUES ('Rate Limit', $1, '', 'RL') RETURNING id`, slug,
	).Scan(&id); err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1`, id)
		_, _ = pool.Exec(context.Background(), testutil.DeleteWorkspaceByID, id)
	})
	for _, userID := range members {
		if _, err := pool.Exec(ctx, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')`, id, userID); err != nil {
			t.Fatalf("insert member: %v", err)
		}
	}
	return id
}

func (f *apiRateLimitFixture) limiter(t *testing.T, cfg APIRateLimitConfig, gates entitlement.Provider) *APIRateLimiter {
	t.Helper()
	l := NewAPIRateLimiter(cfg, APIRateLimitDeps{Redis: f.rdb, Queries: f.queries, Gates: gates, Metrics: f.metrics})
	if l == nil {
		t.Fatal("limiter is off")
	}
	return l
}

type recordedAPIRateLimitMetrics struct {
	mu    sync.Mutex
	calls map[string]int
}

func (m *recordedAPIRateLimitMetrics) RecordAPIRateLimitDecision(class, decision string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.calls == nil {
		m.calls = make(map[string]int)
	}
	m.calls[class+"/"+decision]++
}

func (m *recordedAPIRateLimitMetrics) count(class APIRateLimitClass, decision string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[string(class)+"/"+decision]
}

// patRequest is a request Auth has already verified as a PAT.
func patRequest(userID, tokenID, boundWorkspace, workspaceHeader string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
	r.Header.Set("X-User-ID", userID)
	if workspaceHeader != "" {
		r.Header.Set("X-Workspace-ID", workspaceHeader)
	}
	return r.WithContext(WithPersonalAccessToken(r.Context(), PATAuth{UserID: userID, TokenID: tokenID, WorkspaceID: boundWorkspace}))
}

func sessionRequest(userID, workspaceHeader string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
	r.Header.Set("X-User-ID", userID)
	if workspaceHeader != "" {
		r.Header.Set("X-Workspace-ID", workspaceHeader)
	}
	return r
}

// taskRequest is a request Auth has already verified as a task token: a run
// of an agent agentOwnerID owns, on a runtime runtimeOwnerID owns. An empty
// agentOwnerID is an agent nobody owns.
func taskRequest(runtimeOwnerID, agentOwnerID, workspaceID, taskID string) *http.Request {
	r := sessionRequest(runtimeOwnerID, workspaceID)
	r.Header.Set("X-Actor-Source", "task_token")
	r.Header.Set("X-Task-ID", taskID)
	runtimeOwner, _ := util.ParseUUID(runtimeOwnerID)
	agentOwner, _ := util.ParseUUID(agentOwnerID)
	return r.WithContext(WithTaskRun(r.Context(), NewTaskRun(runtimeOwner, agentOwner, pgtype.UUID{}, pgtype.UUID{})))
}

func serveLimited(l *APIRateLimiter, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	l.Middleware(okHandler).ServeHTTP(rec, r)
	return rec
}

func wantStatus(t *testing.T, rec *httptest.ResponseRecorder, want int, label string) {
	t.Helper()
	if rec.Code != want {
		t.Fatalf("%s: status = %d, want %d (body %s)", label, rec.Code, want, rec.Body.String())
	}
}

func enforce(patPerHour int) APIRateLimitConfig {
	return APIRateLimitConfig{Action: entitlement.ActionEnforce, PATPerHour: patPerHour}
}

// Every PAT a person holds draws from one bucket per workspace; another
// person, or the same person in another workspace, has a bucket of their own.
func TestAPIRateLimitPATBucketsPerPersonAndWorkspace(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	l := f.limiter(t, enforce(3), nil)

	wantStatus(t, serveLimited(l, patRequest(f.alice, "token-1", "", f.ws1)), http.StatusOK, "alice token 1")
	wantStatus(t, serveLimited(l, patRequest(f.alice, "token-1", "", f.ws1)), http.StatusOK, "alice token 1")
	wantStatus(t, serveLimited(l, patRequest(f.alice, "token-2", "", f.ws1)), http.StatusOK, "alice token 2")
	refused := serveLimited(l, patRequest(f.alice, "token-2", "", f.ws1))
	wantStatus(t, refused, http.StatusTooManyRequests, "alice's fourth request in ws1, any token")

	wantStatus(t, serveLimited(l, patRequest(f.bob, "token-3", "", f.ws1)), http.StatusOK, "bob in ws1")
	wantStatus(t, serveLimited(l, patRequest(f.alice, "token-1", "", f.ws2)), http.StatusOK, "alice in ws2")
	// A PAT bound to a workspace counts there whatever header it sends.
	wantStatus(t, serveLimited(l, patRequest(f.alice, "token-4", f.ws1, "")), http.StatusTooManyRequests, "alice's ws1-bound token")

	// Outside a workspace alice has one more bucket. A workspace she is not
	// a member of, or a malformed ID, counts there too: a made-up workspace
	// cannot open a fresh bucket.
	for i, header := range []string{"", f.ws3, "not-a-uuid"} {
		wantStatus(t, serveLimited(l, patRequest(f.alice, "token-1", "", header)), http.StatusOK, "alice outside a workspace "+strconv.Itoa(i))
	}
	wantStatus(t, serveLimited(l, patRequest(f.alice, "token-1", "", uuid.NewString())), http.StatusTooManyRequests, "alice with a random workspace")
	if f.metrics.count(APIRateLimitPAT, APIRateLimitReject) != 3 {
		t.Fatalf("metrics = %+v, want three rejections", f.metrics.calls)
	}
}

// The bucket follows the workspace a request acts on. The server reads a slug
// before an ID, and ?workspace_id as well as X-Workspace-ID, so an ID that may
// disagree with the workspace acted on counts in the person's own bucket: a
// person in several workspaces cannot multiply one workspace's limit.
func TestAPIRateLimitBucketFollowsWorkspaceActedOn(t *testing.T) {
	withQuery := func(r *http.Request, query string) *http.Request {
		r.URL.RawQuery = query
		return r
	}
	withSlug := func(r *http.Request) *http.Request {
		r.Header.Set("X-Workspace-Slug", "acme")
		return r
	}

	t.Run("a workspace_id query counts in its workspace", func(t *testing.T) {
		f := newAPIRateLimitFixture(t)
		l := f.limiter(t, enforce(2), nil)
		for i := 0; i < 2; i++ {
			wantStatus(t, serveLimited(l, withQuery(patRequest(f.alice, "t", "", ""), "workspace_id="+f.ws1)), http.StatusOK, "query names ws1")
		}
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusTooManyRequests, "header names ws1")
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", "")), http.StatusOK, "alice's own bucket")
	})

	t.Run("two different IDs count in the person's bucket", func(t *testing.T) {
		f := newAPIRateLimitFixture(t)
		l := f.limiter(t, enforce(2), nil)
		wantStatus(t, serveLimited(l, withQuery(patRequest(f.alice, "t", "", f.ws2), "workspace_id="+f.ws1)), http.StatusOK, "header ws2, query ws1")
		wantStatus(t, serveLimited(l, withQuery(patRequest(f.alice, "t", "", f.ws1), "workspace_id="+f.ws2)), http.StatusOK, "header ws1, query ws2")
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", "")), http.StatusTooManyRequests, "alice's own bucket")
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusOK, "ws1 untouched")
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws2)), http.StatusOK, "ws2 untouched")
	})

	t.Run("a PAT request naming a slug counts in the person's bucket", func(t *testing.T) {
		f := newAPIRateLimitFixture(t)
		l := f.limiter(t, enforce(2), nil)
		wantStatus(t, serveLimited(l, withSlug(patRequest(f.alice, "t", "", f.ws1))), http.StatusOK, "slug header and ws1")
		wantStatus(t, serveLimited(l, withQuery(patRequest(f.alice, "t", "", f.ws1), "workspace_slug=acme")), http.StatusOK, "slug query and ws1")
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", "")), http.StatusTooManyRequests, "alice's own bucket")
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusOK, "ws1 untouched")
	})

	t.Run("the app's sessions send a slug with its ID and keep the workspace bucket", func(t *testing.T) {
		f := newAPIRateLimitFixture(t)
		l := f.limiter(t, APIRateLimitConfig{Action: entitlement.ActionEnforce, SessionPerHour: 2}, nil)
		for i := 0; i < 2; i++ {
			wantStatus(t, serveLimited(l, withSlug(sessionRequest(f.alice, f.ws1))), http.StatusOK, "session in ws1")
		}
		wantStatus(t, serveLimited(l, withSlug(sessionRequest(f.alice, f.ws1))), http.StatusTooManyRequests, "session's ws1 bucket")
		wantStatus(t, serveLimited(l, sessionRequest(f.alice, "")), http.StatusOK, "session's own bucket")
	})
}

// A guest counts in its workspace's bucket but never enters the membership
// cache, which every other reader takes for a member who is not a guest.
func TestAPIRateLimitNeverCachesAGuest(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	guestOf := insertRateLimitWorkspace(t, f.pool)
	if _, err := f.pool.Exec(context.Background(),
		`INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'guest')`, guestOf, f.bob); err != nil {
		t.Fatalf("insert guest: %v", err)
	}
	l := f.limiter(t, enforce(1), nil)
	wantStatus(t, serveLimited(l, patRequest(f.bob, "t", "", guestOf)), http.StatusOK, "guest in its workspace")
	wantStatus(t, serveLimited(l, patRequest(f.bob, "t", "", guestOf)), http.StatusTooManyRequests, "the guest's workspace bucket")
	wantStatus(t, serveLimited(l, patRequest(f.bob, "t", "", "")), http.StatusOK, "the guest's own bucket")

	cache := auth.NewMembershipCache(f.rdb)
	if cached, err := cache.Lookup(context.Background(), f.bob, guestOf); err != nil || cached {
		t.Fatalf("guest cached = %v, err = %v; the limiter must not cache a guest", cached, err)
	}
	wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusOK, "member in ws1")
	if cached, err := cache.Lookup(context.Background(), f.alice, f.ws1); err != nil || !cached {
		t.Fatalf("member cached = %v, err = %v; want cached", cached, err)
	}
}

// The bucket holds the hourly limit and refills at limit/3600 per second;
// every counted response says so, and a refusal follows the 429 contract.
func TestAPIRateLimitLeakyBucketHeadersAndRefusal(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	l := f.limiter(t, enforce(2), nil)

	before := time.Now()
	first := serveLimited(l, patRequest(f.alice, "t", "", f.ws1))
	wantStatus(t, first, http.StatusOK, "first")
	if first.Header().Get("X-RateLimit-Requests-Limit") != "2" || first.Header().Get("X-RateLimit-Requests-Remaining") != "1" {
		t.Fatalf("first headers = %v", first.Header())
	}
	// One request drains half an hour of a two-per-hour bucket.
	reset, err := strconv.ParseInt(first.Header().Get("X-RateLimit-Requests-Reset"), 10, 64)
	if err != nil {
		t.Fatalf("reset header: %v", err)
	}
	if got := time.UnixMilli(reset).Sub(before); got < 29*time.Minute || got > 31*time.Minute {
		t.Fatalf("reset in %s, want about 30m", got)
	}

	wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusOK, "second")
	refused := serveLimited(l, patRequest(f.alice, "t", "", f.ws1))
	wantStatus(t, refused, http.StatusTooManyRequests, "third")
	if refused.Header().Get("X-RateLimit-Requests-Remaining") != "0" {
		t.Fatalf("refused headers = %v", refused.Header())
	}
	// The next request fits once one slot has leaked out: half an hour.
	retryAfter, err := strconv.Atoi(refused.Header().Get("Retry-After"))
	if err != nil || retryAfter < 1790 || retryAfter > 1800 {
		t.Fatalf("Retry-After = %q, want about 1800", refused.Header().Get("Retry-After"))
	}
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(refused.Body.Bytes(), &body); err != nil {
		t.Fatalf("body: %v", err)
	}
	if body.Code != APIRateLimitCode || !strings.Contains(body.Error, "personal access tokens") ||
		!strings.Contains(body.Error, "2 requests per hour") || !strings.Contains(body.Error, APIRateLimitDocsURL()) {
		t.Fatalf("body = %+v", body)
	}

	// A refused request takes nothing from the bucket: trying again at once
	// does not push the wait further out.
	again := serveLimited(l, patRequest(f.alice, "t", "", f.ws1))
	if next, _ := strconv.Atoi(again.Header().Get("Retry-After")); next > retryAfter {
		t.Fatalf("Retry-After grew from %d to %d after a refusal", retryAfter, next)
	}
}

// With Multica Cloud connected, each workspace's api_requests gate sets its
// PAT limit and action, so the plan decides the limit. Outside a workspace the
// deployment's own limit applies.
func TestAPIRateLimitWorkspacePlanLimit(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	gates := entitlementtest.New()
	setGate := func(workspaceID string, action entitlement.Action, limit int) {
		gates.Set(uuid.MustParse(workspaceID), entitlement.GateAPIRequests, entitlement.Decision{
			Gate: entitlement.Gate{Action: action, Limit: &limit},
		})
	}
	setGate(f.ws1, entitlement.ActionEnforce, 2)
	setGate(f.ws2, entitlement.ActionEnforce, 4)
	l := f.limiter(t, enforce(1), gates)

	for i := 0; i < 2; i++ {
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusOK, "ws1")
	}
	wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusTooManyRequests, "ws1 past its limit")
	for i := 0; i < 4; i++ {
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws2)), http.StatusOK, "ws2")
	}
	wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws2)), http.StatusTooManyRequests, "ws2 past its limit")
	wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", "")), http.StatusOK, "outside a workspace")
	wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", "")), http.StatusTooManyRequests, "outside a workspace, past the deployment limit")

	// A higher limit from Cloud (an upgrade, or a raise for one workspace)
	// applies to the same bucket at once: a bucket used up stays used up, and
	// refills at the new rate.
	if got := retryAfter(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1))); got < 1700 {
		t.Fatalf("Retry-After at 2/hour = %d", got)
	}
	setGate(f.ws1, entitlement.ActionEnforce, 1000)
	if got := retryAfter(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1))); got > 4 {
		t.Fatalf("Retry-After at 1000/hour = %d, want the new refill interval", got)
	}

	// Off, or an observe rollout, never refuses.
	setGate(f.ws2, entitlement.ActionObserve, 4)
	rec := serveLimited(l, patRequest(f.alice, "t", "", f.ws2))
	wantStatus(t, rec, http.StatusOK, "ws2 under observe")
	if rec.Header().Get("X-RateLimit-Requests-Remaining") != "0" {
		t.Fatalf("observe headers = %v", rec.Header())
	}
	if f.metrics.count(APIRateLimitPAT, APIRateLimitWouldReject) != 1 {
		t.Fatalf("metrics = %+v, want one would_reject", f.metrics.calls)
	}
	setGate(f.ws2, entitlement.ActionOff, 4)
	rec = serveLimited(l, patRequest(f.alice, "t", "", f.ws2))
	wantStatus(t, rec, http.StatusOK, "ws2 off")
	if rec.Header().Get("X-RateLimit-Requests-Limit") != "" {
		t.Fatalf("off sent headers: %v", rec.Header())
	}
}

// observe admits every request and reports the ones past the limit; off
// skips the limiter entirely.
func TestAPIRateLimitObserveAndOff(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	l := f.limiter(t, APIRateLimitConfig{Action: entitlement.ActionObserve, PATPerHour: 1}, nil)
	for i := 0; i < 3; i++ {
		rec := serveLimited(l, patRequest(f.alice, "t", "", f.ws1))
		wantStatus(t, rec, http.StatusOK, "observe")
		if rec.Header().Get("X-RateLimit-Requests-Limit") != "1" {
			t.Fatalf("observe headers = %v", rec.Header())
		}
	}
	if f.metrics.count(APIRateLimitPAT, APIRateLimitWouldReject) != 2 || f.metrics.count(APIRateLimitPAT, APIRateLimitAllow) != 1 {
		t.Fatalf("metrics = %+v", f.metrics.calls)
	}

	for _, cfg := range []APIRateLimitConfig{
		{Action: entitlement.ActionOff, PATPerHour: 1},
		{Action: entitlement.ActionEnforce},
	} {
		if l := NewAPIRateLimiter(cfg, APIRateLimitDeps{Redis: f.rdb, Queries: f.queries}); l != nil {
			t.Fatalf("config %+v built a limiter", cfg)
		}
	}
	var off *APIRateLimiter
	rec := httptest.NewRecorder()
	off.AuthFailures(off.Middleware(okHandler)).ServeHTTP(rec, patRequest(f.alice, "t", "", f.ws1))
	wantStatus(t, rec, http.StatusOK, "nil limiter")
}

// Sign-in sessions and agent runs have buckets of their own, so a script
// running on a PAT cannot lock its owner out of the app, and they are not
// limited at all unless the deployment sets a limit for them.
func TestAPIRateLimitSessionsAndRunsAreSeparate(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	patOnly := f.limiter(t, enforce(1), nil)
	wantStatus(t, serveLimited(patOnly, patRequest(f.alice, "t", "", f.ws1)), http.StatusOK, "pat")
	wantStatus(t, serveLimited(patOnly, patRequest(f.alice, "t", "", f.ws1)), http.StatusTooManyRequests, "pat past its limit")
	for i := 0; i < 5; i++ {
		for _, r := range []*http.Request{sessionRequest(f.alice, f.ws1), taskRequest(f.alice, f.alice, f.ws1, "task-1")} {
			rec := serveLimited(patOnly, r)
			wantStatus(t, rec, http.StatusOK, "session or run without a limit")
			if rec.Header().Get("X-RateLimit-Requests-Limit") != "" {
				t.Fatalf("uncounted request sent headers: %v", rec.Header())
			}
		}
	}

	all := f.limiter(t, APIRateLimitConfig{Action: entitlement.ActionEnforce, PATPerHour: 1, SessionPerHour: 1, TaskPerHour: 1}, nil)
	wantStatus(t, serveLimited(all, sessionRequest(f.bob, f.ws1)), http.StatusOK, "session")
	refused := serveLimited(all, sessionRequest(f.bob, f.ws1))
	wantStatus(t, refused, http.StatusTooManyRequests, "session past its limit")
	if !strings.Contains(refused.Body.String(), "signed-in sessions") {
		t.Fatalf("session refusal = %s", refused.Body.String())
	}
	wantStatus(t, serveLimited(all, patRequest(f.bob, "t", "", f.ws1)), http.StatusOK, "bob's pat after his session ran out")
	wantStatus(t, serveLimited(all, taskRequest(f.bob, f.bob, f.ws1, "task-2")), http.StatusOK, "bob's agent after his session and pat ran out")
}

// Every run of a person's agents in a workspace draws from one bucket, so
// starting more runs adds no allowance. The person is the agent's owner,
// whoever's runtime the run is on; an agent nobody owns counts against the
// runtime's owner.
func TestAPIRateLimitAgentRunsCountPerAgentOwner(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	l := f.limiter(t, APIRateLimitConfig{Action: entitlement.ActionEnforce, PATPerHour: 2, TaskPerHour: 2}, nil)

	wantStatus(t, serveLimited(l, taskRequest(f.alice, f.alice, f.ws1, "run-1")), http.StatusOK, "alice's agents, run 1")
	wantStatus(t, serveLimited(l, taskRequest(f.alice, f.alice, f.ws1, "run-2")), http.StatusOK, "alice's agents, run 2")
	refused := serveLimited(l, taskRequest(f.alice, f.alice, f.ws1, "run-3"))
	wantStatus(t, refused, http.StatusTooManyRequests, "alice's agents, a new run past the limit")
	if !strings.Contains(refused.Body.String(), "each agent owner") {
		t.Fatalf("agent run refusal = %s", refused.Body.String())
	}

	// A runtime lent to someone else does not move the count to its owner.
	wantStatus(t, serveLimited(l, taskRequest(f.bob, f.alice, f.ws1, "run-4")), http.StatusTooManyRequests, "alice's agent on bob's runtime")
	wantStatus(t, serveLimited(l, taskRequest(f.bob, f.bob, f.ws1, "run-5")), http.StatusOK, "bob's agent on his own runtime")
	wantStatus(t, serveLimited(l, taskRequest(f.alice, f.bob, f.ws1, "run-6")), http.StatusOK, "bob's agent on alice's runtime")
	wantStatus(t, serveLimited(l, taskRequest(f.alice, f.bob, f.ws1, "run-7")), http.StatusTooManyRequests, "bob's agents past the limit")

	// Another workspace, and alice's own tokens, have buckets of their own.
	wantStatus(t, serveLimited(l, taskRequest(f.alice, f.alice, f.ws2, "run-8")), http.StatusOK, "alice's agent in ws2")
	wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusOK, "alice's pat in ws1")

	// An agent nobody owns shares the bucket of the runtime owner's agents.
	wantStatus(t, serveLimited(l, taskRequest(f.bob, "", f.ws2, "run-9")), http.StatusOK, "unowned agent on bob's runtime")
	wantStatus(t, serveLimited(l, taskRequest(f.alice, f.bob, f.ws2, "run-10")), http.StatusOK, "bob's agent in ws2")
	wantStatus(t, serveLimited(l, taskRequest(f.bob, "", f.ws2, "run-11")), http.StatusTooManyRequests, "unowned agent past bob's limit")
}

// A real task token counts against its agent's owner: Auth reads the owner
// along with the token, and the limiter runs after it. Two runs of alice's
// agent draw from her bucket, though one of them is on bob's runtime.
func TestAPIRateLimitReadsTheAgentOwnerFromTheTaskToken(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	l := f.limiter(t, APIRateLimitConfig{Action: entitlement.ActionEnforce, TaskPerHour: 1}, nil)
	handler := Auth(f.queries, nil, nil)(l.Middleware(okHandler))
	ctx := context.Background()

	// The workspace's cleanup deletes these rows with it.
	var runtimeID, agentID string
	if err := f.pool.QueryRow(ctx, `
		INSERT INTO agent_runtime (workspace_id, daemon_id, name, runtime_mode, provider, status, device_info, metadata, last_seen_at)
		VALUES ($1, NULL, 'Rate limit runtime', 'local', 'ratelimit_runtime', 'online', '', '{}'::jsonb, now())
		RETURNING id::text`, f.ws1).Scan(&runtimeID); err != nil {
		t.Fatalf("insert runtime: %v", err)
	}
	if err := f.pool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, runtime_id, visibility, max_concurrent_tasks, owner_id)
		VALUES ($1, 'ratelimit-agent', '', 'local', '{}'::jsonb, $2, 'workspace', 2, $3)
		RETURNING id::text`, f.ws1, runtimeID, f.alice).Scan(&agentID); err != nil {
		t.Fatalf("insert agent: %v", err)
	}
	runToken := func(runtimeOwnerID string) string {
		t.Helper()
		var taskID string
		if err := f.pool.QueryRow(ctx, `
			INSERT INTO agent_task_queue (agent_id, runtime_id, status, priority)
			VALUES ($1, $2, 'running', 0)
			RETURNING id::text`, agentID, runtimeID).Scan(&taskID); err != nil {
			t.Fatalf("insert task: %v", err)
		}
		token := "mat_ratelimit_" + uuid.NewString()
		if _, err := f.pool.Exec(ctx, `
			INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
			VALUES ($1, $2, $3, $4, $5, now() + interval '1 hour')`,
			auth.HashToken(token), taskID, agentID, f.ws1, runtimeOwnerID); err != nil {
			t.Fatalf("insert task token: %v", err)
		}
		return token
	}
	serve := func(token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}

	wantStatus(t, serve(runToken(f.alice)), http.StatusOK, "alice's agent on her own runtime")
	wantStatus(t, serve(runToken(f.bob)), http.StatusTooManyRequests, "another run of alice's agent, on bob's runtime")
}

// A Redis that is down, or a Cloud policy that does not arrive in time,
// admits the request rather than failing or delaying it.
func TestAPIRateLimitFailsOpen(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	down := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, ContextTimeoutEnabled: true})
	t.Cleanup(func() { _ = down.Close() })
	metrics := &recordedAPIRateLimitMetrics{}
	l := NewAPIRateLimiter(enforce(1), APIRateLimitDeps{Redis: down, Queries: f.queries, Metrics: metrics})
	for i := 0; i < 3; i++ {
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", "")), http.StatusOK, "redis down")
	}
	if metrics.count(APIRateLimitPAT, APIRateLimitFailOpen) != 3 {
		t.Fatalf("metrics = %+v, want three fail_open", metrics.calls)
	}

	// With the membership cache down too, a request naming its workspace is
	// admitted at once: the database does not take every membership check.
	pool := openPool(t)
	t.Cleanup(pool.Close)
	counted := &countingDBTX{DBTX: pool}
	metrics = &recordedAPIRateLimitMetrics{}
	l = NewAPIRateLimiter(enforce(1), APIRateLimitDeps{Redis: down, Queries: db.New(counted), Metrics: metrics})
	for i := 0; i < 3; i++ {
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusOK, "redis down, workspace named")
	}
	if n := counted.queries.Load(); n != 0 {
		t.Fatalf("membership checks went to the database %d times while Redis was down", n)
	}
	if metrics.count(APIRateLimitPAT, APIRateLimitFailOpen) != 3 {
		t.Fatalf("metrics = %+v, want three fail_open", metrics.calls)
	}

	slow := &slowGates{release: make(chan struct{})}
	t.Cleanup(func() { close(slow.release) })
	l = f.limiter(t, enforce(1), slow)
	start := time.Now()
	wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusOK, "cloud slow")
	if waited := time.Since(start); waited > 2*apiRateLimitGateWait {
		t.Fatalf("request waited %s for Cloud", waited)
	}
	if f.metrics.count(APIRateLimitPAT, APIRateLimitFailOpen) != 1 {
		t.Fatalf("metrics = %+v, want one fail_open", f.metrics.calls)
	}

	// Cloud failing fast is reported the same way as Cloud being slow.
	l = f.limiter(t, enforce(1), downGates{})
	for i := 0; i < 2; i++ {
		wantStatus(t, serveLimited(l, patRequest(f.alice, "t", "", f.ws1)), http.StatusOK, "cloud down")
	}
	if f.metrics.count(APIRateLimitPAT, APIRateLimitFailOpen) != 3 {
		t.Fatalf("metrics = %+v, want three fail_open in all", f.metrics.calls)
	}
}

type countingDBTX struct {
	db.DBTX
	queries atomic.Int32
}

func (c *countingDBTX) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	c.queries.Add(1)
	return c.DBTX.Query(ctx, sql, args...)
}

func (c *countingDBTX) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	c.queries.Add(1)
	return c.DBTX.QueryRow(ctx, sql, args...)
}

type downGates struct{}

func (downGates) Gate(context.Context, uuid.UUID, entitlement.GateName) entitlement.Decision {
	return entitlement.Decision{Gate: entitlement.Gate{Action: entitlement.ActionOff}, Reason: entitlement.ReasonUnavailable}
}

func retryAfter(t *testing.T, rec *httptest.ResponseRecorder) int {
	t.Helper()
	wantStatus(t, rec, http.StatusTooManyRequests, "refused")
	secs, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil {
		t.Fatalf("Retry-After = %q", rec.Header().Get("Retry-After"))
	}
	return secs
}

type slowGates struct{ release chan struct{} }

func (s *slowGates) Gate(context.Context, uuid.UUID, entitlement.GateName) entitlement.Decision {
	<-s.release
	return entitlement.Decision{}
}

// Failed authentication is limited per client IP. Only Auth's own 401 is
// counted, and a valid request from the same address is never refused.
func TestAPIRateLimitAuthFailures(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	l := f.limiter(t, APIRateLimitConfig{Action: entitlement.ActionEnforce, UnauthenticatedPerHour: 2}, nil)
	fakeAuth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer valid" {
				http.Error(w, `{"error":"invalid token"}`, http.StatusUnauthorized)
				return
			}
			r.Header.Set("X-User-ID", f.alice)
			next.ServeHTTP(w, r)
		})
	}
	var reachedWriter http.ResponseWriter
	handler := l.AuthFailures(fakeAuth(l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reachedWriter = w
		// A handler's own 401 is not an authentication failure.
		w.WriteHeader(http.StatusUnauthorized)
	}))))
	call := func(token, ip string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/me", nil)
		r.RemoteAddr = ip + ":1234"
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}

	first := call("guess-1", "10.1.0.1")
	wantStatus(t, first, http.StatusUnauthorized, "first failure")
	if first.Header().Get("X-RateLimit-Requests-Limit") != "2" || first.Header().Get("X-RateLimit-Requests-Remaining") != "1" ||
		first.Header().Get("X-RateLimit-Requests-Reset") == "" {
		t.Fatalf("counted failure headers = %v", first.Header())
	}
	wantStatus(t, call("", "10.1.0.1"), http.StatusUnauthorized, "second failure")
	refused := call("guess-2", "10.1.0.1")
	wantStatus(t, refused, http.StatusTooManyRequests, "third failure")
	if refused.Header().Get("Retry-After") == "" || refused.Header().Get("X-RateLimit-Requests-Remaining") != "0" ||
		!strings.Contains(refused.Body.String(), APIRateLimitCode) {
		t.Fatalf("refusal = %v %s", refused.Header(), refused.Body.String())
	}
	for i := 0; i < 3; i++ {
		wantStatus(t, call("valid", "10.1.0.1"), http.StatusUnauthorized, "valid credential from the same address reaches the handler")
		if _, wrapped := reachedWriter.(*authFailureWriter); wrapped {
			t.Fatal("handler got the auth-failure writer")
		}
	}
	wantStatus(t, call("guess-3", "10.1.0.2"), http.StatusUnauthorized, "another address")
	if f.metrics.count(APIRateLimitUnauthenticated, APIRateLimitReject) != 1 ||
		f.metrics.count(APIRateLimitUnauthenticated, APIRateLimitAllow) != 3 {
		t.Fatalf("metrics = %+v", f.metrics.calls)
	}
}

// A route can carry a lower limit of its own, reported in the
// X-RateLimit-Endpoint-* headers.
func TestAPIRateLimitEndpoint(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	l := f.limiter(t, enforce(100), nil)
	handler := l.Middleware(l.Endpoint("create_comment", 1, time.Minute)(okHandler))
	serve := func(r *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	first := serve(patRequest(f.alice, "t", "", f.ws1))
	wantStatus(t, first, http.StatusOK, "first")
	if first.Header().Get("X-RateLimit-Endpoint-Name") != "create_comment" ||
		first.Header().Get("X-RateLimit-Endpoint-Requests-Limit") != "1" ||
		first.Header().Get("X-RateLimit-Requests-Limit") != "100" {
		t.Fatalf("headers = %v", first.Header())
	}
	refused := serve(patRequest(f.alice, "t", "", f.ws1))
	wantStatus(t, refused, http.StatusTooManyRequests, "second")
	if !strings.Contains(refused.Body.String(), "create_comment") {
		t.Fatalf("body = %s", refused.Body.String())
	}
	wantStatus(t, serve(patRequest(f.bob, "t", "", f.ws1)), http.StatusOK, "another person")
	// Agent runs count per agent owner here too, and apart from the owner's
	// tokens.
	wantStatus(t, serve(taskRequest(f.alice, f.alice, f.ws1, "run-1")), http.StatusOK, "alice's agents, run 1")
	wantStatus(t, serve(taskRequest(f.alice, f.alice, f.ws1, "run-2")), http.StatusTooManyRequests, "alice's agents, run 2")
}

func TestAPIRateLimitPATByteWeightedCost(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	cfg := APIRateLimitConfig{
		Action:         entitlement.ActionEnforce,
		PATPerHour:     6,
		PATUnitBytes:   DefaultPATUnitBytes,
		SessionPerHour: 6,
		TaskPerHour:    6,
	}
	l := f.limiter(t, cfg, nil)

	serveBody := func(r *http.Request, size int, withContentLength bool, status int) *httptest.ResponseRecorder {
		payload := strings.Repeat("x", size)
		h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if withContentLength {
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte(payload))
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	// Exact 64 KiB boundary still costs 1 unit and omits multi-unit header.
	exact := serveBody(patRequest(f.alice, "t", "", f.ws1), DefaultPATUnitBytes, true, http.StatusOK)
	wantStatus(t, exact, http.StatusOK, "exact 64 KiB")
	if exact.Header().Get("X-RateLimit-Requests-Remaining") != "5" || exact.Header().Get("X-RateLimit-Requests-Cost") != "" {
		t.Fatalf("exact 64 KiB headers = %v", exact.Header())
	}

	// 190 KiB with Content-Length costs ceil(190/64) = 3 units (Remaining: 5 -> 2).
	sized := serveBody(patRequest(f.alice, "t", "", f.ws1), 190<<10, true, http.StatusOK)
	wantStatus(t, sized, http.StatusOK, "190 KiB sized")
	if sized.Header().Get("X-RateLimit-Requests-Cost") != "3" || sized.Header().Get("X-RateLimit-Requests-Remaining") != "2" {
		t.Fatalf("190 KiB headers = %v, want cost=3 remaining=2", sized.Header())
	}

	// Streaming response (no Content-Length) with 300 KiB (cost 5 = 1 + 4 extra)
	// when only 2 units remain: GCRA debt records all 4 extra units rather than
	// clamping at 0, soRetry-After reflects the unpaid deficit (3 units * 600s = 1800s).
	streamed := serveBody(patRequest(f.alice, "t", "", f.ws1), 300<<10, false, http.StatusOK)
	wantStatus(t, streamed, http.StatusOK, "300 KiB streamed on low bucket")
	debtRefused := serveBody(patRequest(f.alice, "t", "", f.ws1), 10, true, http.StatusOK)
	wantStatus(t, debtRefused, http.StatusTooManyRequests, "bucket in GCRA debt")
	if wait := retryAfter(t, debtRefused); wait < 2300 {
		t.Fatalf("Retry-After after 3-unit deficit + 1-unit probe = %ds, want >= 2300s (4 * 600s)", wait)
	}

	// Sessions and agent task tokens are never byte-weighted.
	for i := 0; i < 6; i++ {
		wantStatus(t, serveBody(sessionRequest(f.bob, f.ws1), 256<<10, true, http.StatusOK), http.StatusOK, "session large response")
		wantStatus(t, serveBody(taskRequest(f.bob, f.bob, f.ws1, "run"), 256<<10, true, http.StatusOK), http.StatusOK, "task large response")
	}
}

func TestAPIRateLimitPATConcurrentLargeResponsesAccumulateDebt(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	cfg := APIRateLimitConfig{
		Action:       entitlement.ActionEnforce,
		PATPerHour:   6000,
		PATUnitBytes: DefaultPATUnitBytes,
	}
	l := f.limiter(t, cfg, nil)

	probeReq := patRequest(f.alice, "t", "", f.ws1)
	b, ok := l.bucket(probeReq)
	if !ok {
		t.Fatal("expected PAT bucket")
	}
	// Pre-drain 5,995 of the 6,000/hour units (0.6s per unit). Leaving 5 units
	// (3.0s) instead of 4 avoids 23ns IEEE-754 float64 ULP rounding on 0.6*N in
	// redis_rate's Lua script (which can floor 3.99999996 remaining units to 3
	// or reject the 4th same-microsecond admission), while still exhausting the
	// bucket as soon as the 4 concurrent 2 MiB responses charge their 124 extra
	// units (leaving 123 unpaid debt units => ~74.4s Retry-After vs 39s when
	// max_debt was wrongly clamped to 64).
	preRes, err := l.limiter.AllowN(context.Background(), b.key, redis_rate.Limit{
		Rate:   6000,
		Burst:  6000,
		Period: time.Hour,
	}, 5995)
	if err != nil || preRes.Allowed != 5995 {
		t.Fatalf("pre-drain AllowN res=%v err=%v, want Allowed=5995", preRes, err)
	}

	const workers = 4
	payload := strings.Repeat("x", 2<<20) // 2 MiB => 32 units (1 pre-charged + 31 extra)
	var admittedWg sync.WaitGroup
	admittedWg.Add(workers)
	releaseWrite := make(chan struct{})

	h := l.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		admittedWg.Done()
		<-releaseWrite
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(payload))
	}))

	recs := make([]*httptest.ResponseRecorder, workers)
	var doneWg sync.WaitGroup
	doneWg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer doneWg.Done()
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, patRequest(f.alice, "t", "", f.ws1))
			recs[idx] = rec
		}(i)
	}

	admittedWg.Wait()
	close(releaseWrite)
	doneWg.Wait()

	for i, rec := range recs {
		wantStatus(t, rec, http.StatusOK, "concurrent 2 MiB PAT response")
		if got := rec.Header().Get("X-RateLimit-Requests-Cost"); got != "32" {
			t.Fatalf("worker %d X-RateLimit-Requests-Cost = %q, want 32", i, got)
		}
	}

	// 4 * 31 = 124 extra units minus 1 remaining pre-drain unit = 123 unpaid debt
	// units, plus 1 unit for the next request = 124 * 0.6s = 74.4s (ceil => 75s).
	// Previously max_debt reused DefaultPATMaxExtraUnits (64), clamping Retry-After at ~39s.
	nextRec := httptest.NewRecorder()
	h.ServeHTTP(nextRec, patRequest(f.alice, "t", "", f.ws1))
	wait := retryAfter(t, nextRec)
	if wait < 70 || wait > 78 {
		t.Fatalf("Retry-After after 4 concurrent 2 MiB responses = %ds, want ~75s (123 unpaid debt units, not clamped at 64/39s)", wait)
	}
}

func TestAPIRateLimitHeavyCommentReads(t *testing.T) {
	f := newAPIRateLimitFixture(t)
	issueA := uuid.NewString()
	issueB := uuid.NewString()

	cfg := APIRateLimitConfig{
		Action:                  entitlement.ActionEnforce,
		PATPerHour:              1000,
		PATHeavyCommentsPerHour: 30,
		PATHeavyCommentsBurst:   2,
		PATHeavyCommentBytes:    1024,
	}
	l := f.limiter(t, cfg, nil)

	var handlerCalls atomic.Int32
	var fetchCalls atomic.Int32
	r := chi.NewRouter()
	r.Use(l.Middleware)
	r.With(l.HeavyCommentRead("id")).Get("/api/issues/{id}/comments", func(w http.ResponseWriter, req *http.Request) {
		handlerCalls.Add(1)
		// Simulate identifier resolution ("MUL-42" -> issueA).
		canonical := chi.URLParam(req, "id")
		if canonical == "MUL-42" {
			canonical = issueA
		}
		if !AdmitCommentListFetch(w, req, canonical) {
			return
		}
		fetchCalls.Add(1)

		body := "[]"
		if req.URL.Query().Get("size") == "large" {
			body = strings.Repeat("c", 2048)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	})

	call := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	patCommentsReq := func(user, id, query string) *http.Request {
		path := "/api/issues/" + id + "/comments"
		if query != "" {
			path += "?" + query
		}
		req := patRequest(user, "tok", "", f.ws1)
		req.URL, _ = req.URL.Parse(path)
		return req
	}

	// Small responses never touch the heavy-comment bucket.
	for i := 0; i < 10; i++ {
		wantStatus(t, call(patCommentsReq(f.alice, issueA, "fold=true")), http.StatusOK, "small issue read")
	}

	// Burst of 2 large responses on issueA is admitted.
	wantStatus(t, call(patCommentsReq(f.alice, issueA, "fold=true&size=large")), http.StatusOK, "heavy 1")
	wantStatus(t, call(patCommentsReq(f.alice, issueA, "fold=true&size=large")), http.StatusOK, "heavy 2")

	// 3rd unscoped read by UUID is refused at middleware entry before handler runs.
	beforeHandler := handlerCalls.Load()
	refusedUUID := call(patCommentsReq(f.alice, issueA, "fold=true&size=large"))
	wantStatus(t, refusedUUID, http.StatusTooManyRequests, "heavy 3 by UUID")
	if handlerCalls.Load() != beforeHandler {
		t.Fatalf("handler ran on pre-refused UUID request (%d -> %d)", beforeHandler, handlerCalls.Load())
	}
	if !strings.Contains(refusedUUID.Body.String(), "--since") {
		t.Fatalf("429 message missing --since guidance: %s", refusedUUID.Body.String())
	}

	// Aliasing the same issue by identifier ("MUL-42") is refused in AdmitCommentListFetch before fetch runs.
	beforeFetch := fetchCalls.Load()
	wantStatus(t, call(patCommentsReq(f.alice, "MUL-42", "fold=true&size=large")), http.StatusTooManyRequests, "heavy by identifier alias")
	if fetchCalls.Load() != beforeFetch {
		t.Fatalf("fetch ran on pre-refused identifier alias (%d -> %d)", beforeFetch, fetchCalls.Load())
	}

	// Small incremental --since, summary scans, and bounded --thread --tail still
	// pass immediately — even when summary or bounded tail responses exceed the
	// heavy-byte threshold across many consecutive calls (matching 429 guidance).
	wantStatus(t, call(patCommentsReq(f.alice, issueA, "since=2026-12-25T00:00:00Z")), http.StatusOK, "small --since allowed")
	for i := 0; i < 6; i++ {
		wantStatus(t, call(patCommentsReq(f.alice, issueA, "roots_only=true&summary=true&size=large")), http.StatusOK, "large summary scan exempt from per-issue cap")
		wantStatus(t, call(patCommentsReq(f.alice, issueA, "thread="+uuid.NewString()+"&tail=30&size=large")), http.StatusOK, "large bounded tail exempt from per-issue cap")
	}

	// Oversized --since window (e.g., fixed 3 days ago) is refused post-marshal without leaking the large body.
	refusedSince := call(patCommentsReq(f.alice, issueA, "since=2026-12-20T00:00:00Z&size=large"))
	wantStatus(t, refusedSince, http.StatusTooManyRequests, "oversized --since refused")
	if strings.Contains(refusedSince.Body.String(), "cccc") {
		t.Fatalf("oversized --since leaked body on 429: %d bytes", refusedSince.Body.Len())
	}

	// Another issue, another user, sessions, and agent task tokens are unaffected.
	wantStatus(t, call(patCommentsReq(f.alice, issueB, "fold=true&size=large")), http.StatusOK, "different issue")
	wantStatus(t, call(patCommentsReq(f.bob, issueA, "fold=true&size=large")), http.StatusOK, "different user")

	sessReq := sessionRequest(f.alice, f.ws1)
	sessReq.URL, _ = sessReq.URL.Parse("/api/issues/" + issueA + "/comments?size=large")
	wantStatus(t, call(sessReq), http.StatusOK, "session unaffected")

	tReq := taskRequest(f.alice, f.alice, f.ws1, "task-1")
	tReq.URL, _ = tReq.URL.Parse("/api/issues/" + issueA + "/comments?size=large")
	wantStatus(t, call(tReq), http.StatusOK, "task token unaffected")

	// PATHeavyCommentsAction=observe admits requests past the heavy limit and records would_reject.
	obsCfg := cfg
	obsCfg.PATHeavyCommentsAction = entitlement.ActionObserve
	obsLimiter := f.limiter(t, obsCfg, nil)
	obsRouter := chi.NewRouter()
	obsRouter.With(obsLimiter.HeavyCommentRead("id")).Get("/api/issues/{id}/comments", func(w http.ResponseWriter, _ *http.Request) {
		body := strings.Repeat("c", 2048)
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	})
	rec := httptest.NewRecorder()
	obsRouter.ServeHTTP(rec, patCommentsReq(f.alice, issueA, "fold=true"))
	wantStatus(t, rec, http.StatusOK, "observe admits")
}
