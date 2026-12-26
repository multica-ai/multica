package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

// The request-path caches get a client of their own that honours caller
// deadlines and gives up on every phase of a round trip after
// cacheRedisTimeout, with no retries. The store client it is derived from
// keeps the deployment's settings, so the relay, stores and limiters that
// share those options behave as before.
func TestCacheRedisClientFailsFast(t *testing.T) {
	base := &redis.UniversalOptions{
		Addrs:       []string{"localhost:6379"},
		ClientName:  "multica",
		ReadTimeout: 3 * time.Second,
		MaxRetries:  5,
	}

	cache := newCacheRedisClient(base)
	defer cache.Close()
	got := cache.(*redis.Client).Options()
	if !got.ContextTimeoutEnabled {
		t.Fatal("the cache client ignores context deadlines: the claim caches' 250ms bound " +
			"would be a number nothing enforces")
	}
	for name, d := range map[string]time.Duration{
		"DialTimeout":  got.DialTimeout,
		"ReadTimeout":  got.ReadTimeout,
		"WriteTimeout": got.WriteTimeout,
		"PoolTimeout":  got.PoolTimeout,
	} {
		if d != cacheRedisTimeout {
			t.Errorf("%s = %v, want %v", name, d, cacheRedisTimeout)
		}
	}
	// go-redis normalizes MaxRetries -1 (disabled) to 0.
	if got.MaxRetries != 0 || got.DialerRetries != 1 {
		t.Errorf("MaxRetries = %d, DialerRetries = %d, want 0 and 1", got.MaxRetries, got.DialerRetries)
	}
	if got.ClientName != "multica:cache" {
		t.Errorf("ClientName = %q, want the suffixed name", got.ClientName)
	}

	store := newNamedRedisClient(base, "store")
	defer store.Close()
	storeOptions := store.(*redis.Client).Options()
	if storeOptions.ContextTimeoutEnabled || storeOptions.ReadTimeout != base.ReadTimeout || storeOptions.MaxRetries != base.MaxRetries {
		t.Errorf("store client changed: ContextTimeoutEnabled=%v ReadTimeout=%v MaxRetries=%d",
			storeOptions.ContextTimeoutEnabled, storeOptions.ReadTimeout, storeOptions.MaxRetries)
	}
	if base.ContextTimeoutEnabled || base.ReadTimeout != 3*time.Second || base.MaxRetries != 5 || base.DialTimeout != 0 {
		t.Fatal("newCacheRedisClient mutated the options it was handed")
	}
}

// hungRedisBudget is how long one request-path cache use may take against a
// Redis that never answers. It leaves a loaded CI runner plenty of room over
// cacheRedisTimeout, and is still below the store client's 5s read timeout,
// which it used to wait out once per attempt (four by default).
const hungRedisBudget = 3 * time.Second

// A wedged Redis makes the request-path caches miss and fall back to
// PostgreSQL within their budget, instead of holding the request for the
// store client's socket timeouts and retries. The clients are built the way
// main builds them, all pointed at the same hung Redis, so this also fails if
// a cache is wired back onto the store client.
func TestRequestPathCachesFallBackWhenRedisHangs(t *testing.T) {
	opts := hungRedis(t)
	store := newNamedRedisClient(opts, "store")
	cache := newCacheRedisClient(opts)
	limiter := newClaimRedisClient(opts, "api-ratelimit")
	t.Cleanup(func() {
		_ = store.Close()
		_ = cache.Close()
		_ = limiter.Close()
	})

	f := dbfx.New(testPool, testWorkspaceID, testUserID)
	pat, err := auth.GeneratePATToken()
	if err != nil {
		t.Fatal(err)
	}
	f.Insert(t, "personal_access_token", dbfx.Cols{
		"user_id": f.UserID, "name": "hung redis", "token_hash": auth.HashToken(pat), "token_prefix": pat[:12],
	})
	router, h := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, store,
		RouterOptions{CacheRedis: cache, APIRateLimitRedis: limiter})

	within := func(t *testing.T, what string, fn func()) {
		t.Helper()
		start := time.Now()
		fn()
		if elapsed := time.Since(start); elapsed > hungRedisBudget {
			t.Fatalf("%s took %v against a hung Redis, want under %v", what, elapsed, hungRedisBudget)
		}
	}

	t.Run("PAT request", func(t *testing.T) {
		var rec *httptest.ResponseRecorder
		within(t, "GET /api/me", func() {
			req := httptest.NewRequest(http.MethodGet, "/api/me", nil)
			req.Header.Set("Authorization", "Bearer "+pat)
			rec = httptest.NewRecorder()
			router.ServeHTTP(rec, req)
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d, want 200 from the database fallback: %s", rec.Code, rec.Body)
		}
	})

	t.Run("membership", func(t *testing.T) {
		within(t, "MembershipCache.Get", func() {
			if h.MembershipCache.Get(context.Background(), f.UserID, f.WorkspaceID) {
				t.Error("a hung Redis reported a cached membership")
			}
		})
	})

	t.Run("claim caches", func(t *testing.T) {
		runtimeID := uuid.NewString()
		within(t, "EmptyClaim.Probe", func() {
			if probe := h.TaskService.EmptyClaim.Probe(context.Background(), []string{runtimeID})[0]; probe.Empty {
				t.Error("a hung Redis reported an empty verdict")
			}
		})
		within(t, "EmptyClaim.Bump", func() {
			h.TaskService.EmptyClaim.Bump(context.Background(), runtimeID)
		})
		within(t, "ReclaimCheck.DueRuntimeIDs", func() {
			h.TaskService.ReclaimCheck.DueRuntimeIDs(context.Background(), []string{runtimeID}, time.Now())
		})
	})

	t.Run("task and runtime caches", func(t *testing.T) {
		taskID := uuid.NewString()
		within(t, "TaskSupplementClaimGate.Load", func() {
			if _, _, err := h.TaskSupplementClaimGate.Load(context.Background(), taskID); err == nil {
				t.Error("a hung Redis answered the supplement gate")
			}
		})
		within(t, "TaskSupplementClaimGate.Signal", func() {
			_ = h.TaskSupplementClaimGate.Signal(context.Background(), taskID)
		})
		within(t, "TaskTranscriptWatch.Watched", func() {
			if _, err := h.TaskTranscriptWatch.Watched(context.Background(), taskID); err == nil {
				t.Error("a hung Redis answered the transcript watch")
			}
		})
		within(t, "ModelCatalogCache.Get", func() {
			if _, err := h.ModelCatalogCache.Get(context.Background(), uuid.NewString()); err == nil {
				t.Error("a hung Redis answered the model catalog")
			}
		})
	})
}

// hungRedis returns options for a Redis that accepts connections and never
// answers: wedged rather than down, which is when go-redis waits out its
// timeouts instead of failing at once.
func hungRedis(t *testing.T) *redis.UniversalOptions {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	accepted := make(chan struct{})
	go func() {
		defer close(accepted)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, conn)
			mu.Unlock()
			go func() { _, _ = io.Copy(io.Discard, conn) }()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-accepted
		mu.Lock()
		defer mu.Unlock()
		for _, conn := range conns {
			_ = conn.Close()
		}
	})
	return &redis.UniversalOptions{Addrs: []string{ln.Addr().String()}}
}
