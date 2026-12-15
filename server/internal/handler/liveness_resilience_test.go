package handler

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	redismock "github.com/go-redis/redismock/v9"
	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/redisresilience"
	"github.com/redis/go-redis/v9"
)

// TestRedisLivenessStore_DaemonKeepaliveContracts verifies the strong
// invariants that prevent Redis outages from disconnecting Daemons or causing
// false offline sweeps:
//  1. Touch() returns non-nil ErrCircuitOpen when the breaker is open or the
//     request is degraded (so daemon.go sets needDBWrite=true and writes PG).
//  2. IsAliveBatch() returns (nil, false) when the breaker is open (so the
//     sweeper falls back to the DB 150s window instead of marking live daemons
//     offline).
//  3. IsAliveBatch() uses the looser 250ms batch timeout budget so a 150ms
//     multi-key Pipeline GET succeeds without tripping the global breaker.
func TestRedisLivenessStore_DaemonKeepaliveContracts(t *testing.T) {
	redisresilience.ResetDefaults()
	t.Cleanup(redisresilience.ResetDefaults)

	// Start a delayed RESP server replying in 150ms (>100ms single-key timeout,
	// <250ms batch timeout).
	addr, stop := startDelayedLivenessRESPServer(t, 150*time.Millisecond)
	defer stop()

	cacheClient := redis.NewClient(&redis.Options{
		Addr:                  addr,
		ContextTimeoutEnabled: true,
		MaxRetries:            -1,
		DialTimeout:           200 * time.Millisecond,
		ReadTimeout:           300 * time.Millisecond,
		WriteTimeout:          300 * time.Millisecond,
		PoolTimeout:           100 * time.Millisecond,
	})
	defer cacheClient.Close()

	store := NewRedisLivenessStore(cacheClient)

	// 150ms bulk Pipeline GET MUST succeed under IsAliveBatch's 250ms budget
	// and MUST NOT trip the breaker.
	alive, ok := store.IsAliveBatch(context.Background(), []string{"rt-1", "rt-2"})
	if !ok {
		t.Fatal("IsAliveBatch should succeed within its 250ms budget for a 150ms pipeline response")
	}
	if !alive["rt-1"] || !alive["rt-2"] {
		t.Fatalf("expected rt-1 and rt-2 alive, got %v", alive)
	}
	if redisresilience.DefaultCacheBreaker().IsOpen() {
		t.Fatal("successful IsAliveBatch must not open breaker")
	}

	// Request-degraded Touch() MUST return non-nil ErrCircuitOpen (never nil!).
	degradedCtx := redisresilience.WithRequestState(context.Background())
	redisresilience.MarkRequestDegraded(degradedCtx)
	if err := store.Touch(degradedCtx, "rt-1", 45*time.Second); !errors.Is(err, redisresilience.ErrCircuitOpen) {
		t.Fatalf("Touch on degraded request err = %v, want ErrCircuitOpen", err)
	}

	// Trip breaker to OPEN:
	for i := 0; i < 5; i++ {
		redisresilience.DefaultCacheBreaker().RecordFailure(false)
	}
	if !redisresilience.DefaultCacheBreaker().IsOpen() {
		t.Fatal("expected breaker open")
	}

	// Open-breaker Touch() MUST return non-nil ErrCircuitOpen immediately.
	start := time.Now()
	if err := store.Touch(context.Background(), "rt-1", 45*time.Second); !errors.Is(err, redisresilience.ErrCircuitOpen) {
		t.Fatalf("Touch on open breaker err = %v, want ErrCircuitOpen", err)
	}
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
		t.Fatalf("open-breaker Touch took %v, want <20ms", elapsed)
	}

	// Open-breaker IsAliveBatch() MUST return (nil, false) immediately so the
	// sweeper degrades to DB last_seen_at window.
	start = time.Now()
	alive, ok = store.IsAliveBatch(context.Background(), []string{"rt-1"})
	if ok || alive != nil {
		t.Fatalf("IsAliveBatch on open breaker = (%v, %v), want (nil, false)", alive, ok)
	}
	if elapsed := time.Since(start); elapsed > 20*time.Millisecond {
		t.Fatalf("open-breaker IsAliveBatch took %v, want <20ms", elapsed)
	}
}

func TestDaemonRPCHandler_RequestStateIsolatedPerRPC(t *testing.T) {
	// A long-lived Daemon WS connection context MUST NOT be mutated or carry a
	// shared degraded flag across RPC invocations.
	connCtx := context.Background()
	h := &Handler{}

	_, _, _ = h.DaemonRPCHandler(connCtx, daemonws.ClientIdentity{}, "unknown.method", nil)
	if redisresilience.RequestDegraded(connCtx) {
		t.Fatal("DaemonRPCHandler must never attach or degrade state on the WS connection context")
	}

	// Even if a caller passes an already-degraded context, WithRequestState in
	// DaemonRPCHandler allocates a fresh per-RPC state.
	rpcCtx := redisresilience.WithRequestState(connCtx)
	redisresilience.MarkRequestDegraded(rpcCtx)
	fresh := redisresilience.WithRequestState(rpcCtx)
	if redisresilience.RequestDegraded(fresh) {
		t.Fatal("fresh per-RPC request state must start clean")
	}
}

func startDelayedLivenessRESPServer(t *testing.T, delay time.Duration) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen delayed liveness RESP: %v", err)
	}
	done := make(chan struct{})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				for {
					cmd, err := readLivenessRESPCommand(r)
					if err != nil {
						return
					}
					if len(cmd) == 0 {
						continue
					}
					name := strings.ToUpper(cmd[0])
					if name == "HELLO" {
						_, _ = io.WriteString(c, "-ERR unknown command 'HELLO'\r\n")
						continue
					}
					if name == "CLIENT" {
						_, _ = io.WriteString(c, "+OK\r\n")
						continue
					}
					// Delay only on the first command of a pipeline (when reader buffer
					// is empty after reading, wait once; simplified: split delay across
					// pipeline GETs by delaying only on the last key or fixed per-batch).
					if name == "GET" && strings.HasSuffix(cmd[1], "rt-1") {
						select {
						case <-done:
							return
						case <-time.After(delay):
						}
					}
					if name == "GET" {
						_, _ = io.WriteString(c, "$1\r\n1\r\n")
					} else {
						_, _ = io.WriteString(c, "+OK\r\n")
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), func() {
		close(done)
		_ = ln.Close()
	}
}

func readLivenessRESPCommand(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, "*") {
		return strings.Fields(line), nil
	}
	n, err := strconv.Atoi(line[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		hdr, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		hdr = strings.TrimRight(hdr, "\r\n")
		if !strings.HasPrefix(hdr, "$") {
			return nil, io.ErrUnexpectedEOF
		}
		sz, err := strconv.Atoi(hdr[1:])
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:sz]))
	}
	return args, nil
}

func TestHeartbeatRedisPipeline_TwoClientWiringAndOpenBreaker(t *testing.T) {
	redisresilience.ResetDefaults()
	t.Cleanup(redisresilience.ResetDefaults)

	cacheDB, cacheMock := redismock.NewClientMock()
	storeDB, storeMock := redismock.NewClientMock()

	liveness := NewRedisLivenessStore(cacheDB)
	breaker := redisresilience.NewCircuitBreaker(redisresilience.BreakerConfig{
		FailureThreshold: 2,
		OpenDuration:     10 * time.Second,
	})
	liveness.breaker = breaker

	updateStore := NewRedisUpdateStore(storeDB)
	modelListStore := NewRedisModelListStore(storeDB)
	localSkillListStore := NewRedisLocalSkillListStore(storeDB)
	localSkillImportStore := NewRedisLocalSkillImportStore(storeDB)
	updateStore.SetHeartbeatProbeClient(cacheDB)
	modelListStore.SetHeartbeatProbeClient(cacheDB)
	localSkillListStore.SetHeartbeatProbeClient(cacheDB)
	localSkillImportStore.SetHeartbeatProbeClient(cacheDB)

	h := &Handler{
		LivenessStore:         liveness,
		UpdateStore:           updateStore,
		ModelListStore:        modelListStore,
		LocalSkillListStore:   localSkillListStore,
		LocalSkillImportStore: localSkillImportStore,
	}

	if got := h.heartbeatRedisPipeline(); got != cacheDB {
		t.Fatalf("heartbeatRedisPipeline() = %v, want cacheDB (%v)", got, cacheDB)
	}

	// Healthy path: single 5-command pipeline executes on cacheDB; storeDB sees zero calls.
	const rtID = "rt-pipe-1"
	cacheMock.ExpectSet(runtimeLivenessKey(rtID), "1", runtimeLivenessTTL).SetVal("OK")
	cacheMock.ExpectZCard(updatePendingKey(rtID)).SetVal(1)
	cacheMock.ExpectZCard(modelListPendingKey(rtID)).SetVal(0)
	cacheMock.ExpectZCard(localSkillListPendingKey(rtID)).SetVal(2)
	cacheMock.ExpectZCard(localSkillImportPendingKey(rtID)).SetVal(0)

	round := h.runHeartbeatRedisRound(context.Background(), rtID, rtID)
	if round == nil {
		t.Fatal("expected non-nil heartbeatRedisRound")
	}
	if round.TouchErr != nil {
		t.Fatalf("TouchErr = %v, want nil", round.TouchErr)
	}
	if !round.Update.Has || round.ModelList.Has || !round.LocalSkillList.Has || round.LocalSkillImport.Has {
		t.Fatalf("unexpected probe results: %+v", round)
	}
	if err := cacheMock.ExpectationsWereMet(); err != nil {
		t.Fatalf("cacheMock expectations: %v", err)
	}
	if err := storeMock.ExpectationsWereMet(); err != nil {
		t.Fatalf("storeMock should not receive steady-state heartbeat probes: %v", err)
	}

	// Open the breaker and verify runHeartbeatRedisRound skips Redis in 0ms and
	// returns ErrCircuitOpen on TouchErr (triggering PG fallback) and all probes.
	breaker.RecordFailure(false)
	breaker.RecordFailure(false)
	if !breaker.IsOpen() {
		t.Fatal("breaker should be open after 2 failures")
	}

	openRound := h.runHeartbeatRedisRound(context.Background(), rtID, rtID)
	if openRound == nil {
		t.Fatal("expected non-nil heartbeatRedisRound while breaker is open")
	}
	if !errors.Is(openRound.TouchErr, redisresilience.ErrCircuitOpen) {
		t.Fatalf("open TouchErr = %v, want ErrCircuitOpen", openRound.TouchErr)
	}
	if !errors.Is(openRound.Update.Err, redisresilience.ErrCircuitOpen) ||
		!errors.Is(openRound.ModelList.Err, redisresilience.ErrCircuitOpen) ||
		!errors.Is(openRound.LocalSkillList.Err, redisresilience.ErrCircuitOpen) ||
		!errors.Is(openRound.LocalSkillImport.Err, redisresilience.ErrCircuitOpen) {
		t.Fatalf("expected all open probes to carry ErrCircuitOpen, got %+v", openRound)
	}
	if err := cacheMock.ExpectationsWereMet(); err != nil {
		t.Fatalf("open breaker must not touch cacheDB: %v", err)
	}
	if err := storeMock.ExpectationsWereMet(); err != nil {
		t.Fatalf("open breaker must not touch storeDB: %v", err)
	}
}
