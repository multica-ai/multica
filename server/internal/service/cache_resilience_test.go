package service

import (
	"context"
	"net"
	"testing"
	"time"

	redismock "github.com/go-redis/redismock/v9"
	"github.com/multica-ai/multica/server/internal/redisresilience"
	"github.com/redis/go-redis/v9"
)

func TestClaimCaches_DegradeZeroMsAndExemptBump(t *testing.T) {
	redisresilience.ResetDefaults()
	t.Cleanup(redisresilience.ResetDefaults)

	// Blackhole TCP listener to verify 100ms timeout + request-level 0ms skip.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen blackhole: %v", err)
	}
	defer ln.Close()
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

	bhClient := redis.NewClient(&redis.Options{
		Addr:                  ln.Addr().String(),
		ContextTimeoutEnabled: true,
		MaxRetries:            -1,
		DialTimeout:           200 * time.Millisecond,
		ReadTimeout:           300 * time.Millisecond,
		WriteTimeout:          300 * time.Millisecond,
		PoolTimeout:           100 * time.Millisecond,
	})
	defer bhClient.Close()

	emptyCache := NewEmptyClaimCache(bhClient)
	reclaimCache := NewReclaimCheckCache(bhClient)

	reqCtx := redisresilience.WithRequestState(context.Background())

	start1 := time.Now()
	if emptyCache.IsEmpty(reqCtx, "rt-1") {
		t.Fatal("IsEmpty should fail open (false) on blackhole Redis")
	}
	if elapsed := time.Since(start1); elapsed > 450*time.Millisecond {
		t.Fatalf("first blackhole IsEmpty took %v, want bounded near %v", elapsed, emptyClaimRedisTimeout)
	}
	if !redisresilience.RequestDegraded(reqCtx) {
		t.Fatal("request should be marked degraded after IsEmpty timeout")
	}

	// All subsequent degradable calls in the SAME request skip Redis in ~0ms.
	startRest := time.Now()
	_ = emptyCache.CurrentVersion(reqCtx, "rt-1")
	emptyCache.MarkEmpty(reqCtx, "rt-1", 0)
	probes := emptyCache.Probe(reqCtx, []string{"rt-1", "rt-2"})
	if len(probes) != 2 || probes[0].Empty || probes[0].Version != 0 || probes[1].Empty || probes[1].Version != 0 {
		t.Fatalf("Probe on degraded request should return zero-value probes, got %+v", probes)
	}
	emptyCache.MarkEmptyMany(reqCtx, map[string]int64{"rt-1": 1})

	due := reclaimCache.DueRuntimeIDs(reqCtx, []string{"rt-1", "rt-2"}, time.Now())
	if len(due) != 2 || due[0] != "rt-1" || due[1] != "rt-2" {
		t.Fatalf("DueRuntimeIDs on degraded request must fail open to all runtimes, got %v", due)
	}
	reclaimCache.Track(reqCtx, "rt-1", "task-1", time.Now().Add(time.Minute))
	reclaimCache.TrackLater(reqCtx, "rt-1", "task-1", time.Now().Add(2*time.Minute))
	reclaimCache.Forget(reqCtx, "rt-1", "task-1")
	reclaimCache.MarkChecked(reqCtx, []string{"rt-1"}, time.Now(), time.Now().Add(time.Minute))

	if restElapsed := time.Since(startRest); restElapsed > 20*time.Millisecond {
		t.Fatalf("subsequent degraded claim-cache calls took %v, want <20ms", restElapsed)
	}

	// Trip the shared breaker to OPEN and verify Bump is STILL EXEMPT.
	for i := 0; i < 5; i++ {
		redisresilience.DefaultCacheBreaker().RecordFailure(false)
	}
	if !redisresilience.DefaultCacheBreaker().IsOpen() {
		t.Fatal("expected shared cache breaker to be open")
	}

	mockRDB, mock := redismock.NewClientMock()
	exemptCache := NewEmptyClaimCache(mockRDB)
	mock.ExpectIncr(emptyClaimVersion("rt-bump")).SetVal(1)
	mock.ExpectExpire(emptyClaimVersion("rt-bump"), emptyClaimVersionTTL).SetVal(true)

	exemptCache.Bump(reqCtx, "rt-bump")
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("EmptyClaimCache.Bump must remain exempt when breaker is open and request is degraded: %v", err)
	}
}
