package auth

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"

	redismock "github.com/go-redis/redismock/v9"
	"github.com/multica-ai/multica/server/internal/redisresilience"
	"github.com/redis/go-redis/v9"
)

func newBlackholeCacheClient(t *testing.T) (*redis.Client, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen blackhole: %v", err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 256)
				for {
					if _, err := c.Read(buf); err != nil {
						return
					}
				}
			}(conn)
		}
	}()
	client := redis.NewClient(&redis.Options{
		Addr:                  ln.Addr().String(),
		ContextTimeoutEnabled: true,
		MaxRetries:            -1,
		DialTimeout:           200 * time.Millisecond,
		ReadTimeout:           300 * time.Millisecond,
		WriteTimeout:          300 * time.Millisecond,
		PoolTimeout:           100 * time.Millisecond,
	})
	return client, func() {
		_ = client.Close()
		_ = ln.Close()
	}
}

func TestAuthCaches_BlackholeTimeoutAndRequestDegradedZeroMsSkip(t *testing.T) {
	redisresilience.ResetDefaults()
	t.Cleanup(redisresilience.ResetDefaults)

	rdb, cleanup := newBlackholeCacheClient(t)
	defer cleanup()

	patCache := NewPATCache(rdb)
	daemonCache := NewDaemonTokenCache(rdb)
	memberCache := NewMembershipCache(rdb)
	var dbCalls atomic.Int32
	accountStates := NewAccountStates(rdb, func(ctx context.Context, userID string) (bool, error) {
		dbCalls.Add(1)
		return false, nil
	})

	// Single request hitting multiple caches against a blackhole Redis:
	// 1st op times out at ~100ms, subsequent ops skip in ~0ms.
	reqCtx := redisresilience.WithRequestState(context.Background())

	start1 := time.Now()
	if _, ok := patCache.Get(reqCtx, "hash-1"); ok {
		t.Fatal("expected cache miss on blackhole Redis")
	}
	d1 := time.Since(start1)
	if d1 > 300*time.Millisecond {
		t.Fatalf("first blackhole PATCache.Get took %v, want bounded near 100ms", d1)
	}
	if !redisresilience.RequestDegraded(reqCtx) {
		t.Fatal("request should be marked degraded after first Redis timeout")
	}

	// Remaining ops in the SAME request must skip Redis in 0ms and fall back cleanly.
	startRest := time.Now()
	patCache.Set(reqCtx, "hash-1", "user-1", time.Minute)
	if _, ok := daemonCache.Get(reqCtx, "daemon-hash-1"); ok {
		t.Fatal("DaemonTokenCache.Get should degrade to miss without error")
	}
	daemonCache.Set(reqCtx, "daemon-hash-1", DaemonTokenIdentity{WorkspaceID: "ws", DaemonID: "d"}, time.Minute)
	deleted, err := accountStates.IsDeleted(reqCtx, "user-1")
	if err != nil || deleted {
		t.Fatalf("AccountStates.IsDeleted degraded = (%v, %v), want (false, nil)", deleted, err)
	}
	if memberCache.Get(reqCtx, "user-1", "ws-1") {
		t.Fatal("MembershipCache.Get should degrade to miss")
	}
	memberCache.Set(reqCtx, "user-1", "ws-1")
	if restElapsed := time.Since(startRest); restElapsed > 20*time.Millisecond {
		t.Fatalf("subsequent ops in degraded request took %v, want <20ms (0ms skip)", restElapsed)
	}
	if dbCalls.Load() != 1 {
		t.Fatalf("AccountStates DB loader calls = %d, want 1", dbCalls.Load())
	}
}

func TestAuthCaches_BreakerOpensAfter5ErrorsAndExemptsRevocations(t *testing.T) {
	redisresilience.ResetDefaults()
	t.Cleanup(redisresilience.ResetDefaults)

	// Closed local port -> immediate ECONNREFUSED.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	downRDB := redis.NewClient(&redis.Options{
		Addr:                  closedAddr,
		ContextTimeoutEnabled: true,
		MaxRetries:            -1,
		DialTimeout:           100 * time.Millisecond,
		ReadTimeout:           100 * time.Millisecond,
		WriteTimeout:          100 * time.Millisecond,
		PoolTimeout:           100 * time.Millisecond,
	})
	defer downRDB.Close()

	patCache := NewPATCache(downRDB)
	for i := 0; i < 5; i++ {
		_, _ = patCache.Get(redisresilience.WithRequestState(context.Background()), "hash")
	}
	if !redisresilience.DefaultCacheBreaker().IsOpen() {
		t.Fatal("shared cache breaker should be open after 5 ECONNREFUSED errors")
	}

	// Now swap in a mock Redis client while the shared breaker is STILL OPEN
	// AND the request context is ALSO degraded:
	// - Degradable Get/Set MUST skip Redis (0 mock calls).
	// - Security revocations (Invalidate / MarkDeleted) MUST STILL hit Redis!
	mockRDB, mock := redismock.NewClientMock()
	degradedCtx := redisresilience.WithRequestState(context.Background())
	redisresilience.MarkRequestDegraded(degradedCtx)

	patMock := NewPATCache(mockRDB)
	daemonMock := NewDaemonTokenCache(mockRDB)
	memberMock := NewMembershipCache(mockRDB)
	accountMock := NewAccountStates(mockRDB, func(ctx context.Context, userID string) (bool, error) {
		return true, nil // deleted in DB!
	})

	// Degradable reads/writes skip Redis completely.
	_, _ = patMock.Get(degradedCtx, "h1")
	patMock.Set(degradedCtx, "h1", "u1", time.Minute)
	_, _ = daemonMock.Get(degradedCtx, "d1")
	daemonMock.Set(degradedCtx, "d1", DaemonTokenIdentity{WorkspaceID: "ws", DaemonID: "d"}, time.Minute)
	_ = memberMock.Get(degradedCtx, "u1", "ws1")
	memberMock.Set(degradedCtx, "u1", "ws1")

	// Security revocations MUST execute against Redis despite open breaker & degraded request!
	mock.ExpectSet(patCacheKey("h1"), patRevokedValue, AuthCacheTTL).SetVal("OK")
	mock.ExpectSet(v3PATCacheKey("h1"), patRevokedValue, AuthCacheTTL).SetVal("OK")
	mock.ExpectSet(v2PATCacheKey("h1"), patRevokedValue, AuthCacheTTL).SetVal("OK")
	mock.ExpectDel(legacyPATCacheKey("h1")).SetVal(1)
	patMock.Invalidate(degradedCtx, "h1")

	mock.ExpectDel(daemonTokenCacheKey("d1")).SetVal(1)
	daemonMock.Invalidate(degradedCtx, "d1")

	mock.ExpectSet(membershipKey("u1", "ws1"), membershipRevokedValue, MembershipCacheTTL).SetVal("OK")
	mock.ExpectDel(legacyMembershipKey("u1", "ws1")).SetVal(1)
	memberMock.Invalidate(degradedCtx, "u1", "ws1")

	mock.ExpectSet(accountStateKey("u-del"), accountStateDeleted, accountDeletedTTL).SetVal("OK")
	accountMock.MarkDeleted(degradedCtx, "u-del")

	// AccountStates.IsDeleted when DB returns deleted=true MUST cache locally AND still write Redis.
	mock.ExpectSet(accountStateKey("u-db-del"), accountStateDeleted, accountDeletedTTL).SetVal("OK")
	deleted, err := accountMock.IsDeleted(degradedCtx, "u-db-del")
	if err != nil || !deleted {
		t.Fatalf("IsDeleted(u-db-del) = (%v, %v), want (true, nil)", deleted, err)
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("revocation exemption / skip expectations failed: %v", err)
	}
}

func TestAccountStates_SkipsLiveFillAfterGetErrorWithoutRequestState(t *testing.T) {
	redisresilience.ResetDefaults()
	t.Cleanup(redisresilience.ResetDefaults)

	mockRDB, mock := redismock.NewClientMock()
	a := NewAccountStates(mockRDB, func(ctx context.Context, userID string) (bool, error) {
		return false, nil // live in DB
	})

	// Even with bare context.Background() (no RequestState), when Get hits an
	// infra error, IsDeleted must NOT attempt SetNX live fill.
	mock.ExpectGet(accountStateKey("u-live")).SetErr(context.DeadlineExceeded)
	deleted, err := a.IsDeleted(context.Background(), "u-live")
	if err != nil || deleted {
		t.Fatalf("IsDeleted = (%v, %v), want (false, nil)", deleted, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expected no SetNX live fill after Get infra error: %v", err)
	}
}
