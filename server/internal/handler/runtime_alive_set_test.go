package handler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestParseRuntimeLivenessMode(t *testing.T) {
	for in, want := range map[string]RuntimeLivenessMode{
		"":         RuntimeLivenessLegacy,
		"legacy":   RuntimeLivenessLegacy,
		" Redis ":  RuntimeLivenessRedis,
		"REDIS":    RuntimeLivenessRedis,
		"postgres": RuntimeLivenessLegacy,
	} {
		got, err := ParseRuntimeLivenessMode(in)
		if got != want {
			t.Errorf("ParseRuntimeLivenessMode(%q) = %q, want %q", in, got, want)
		}
		if (err != nil) != (in == "postgres") {
			t.Errorf("ParseRuntimeLivenessMode(%q) error = %v", in, err)
		}
	}
}

// seedAliveScore puts a member in the alive set with a beat `ago` in the past.
func seedAliveScore(t *testing.T, rdb redis.UniversalClient, id string, ago time.Duration) time.Time {
	t.Helper()
	at := time.Now().Add(-ago)
	if err := rdb.ZAdd(context.Background(), runtimeAliveSetKey, redis.Z{Score: float64(at.UnixMicro()), Member: id}).Err(); err != nil {
		t.Fatalf("seed alive score: %v", err)
	}
	return at
}

func aliveScore(t *testing.T, rdb redis.UniversalClient, id string) (time.Time, bool) {
	t.Helper()
	score, err := rdb.ZScore(context.Background(), runtimeAliveSetKey, id).Result()
	if errors.Is(err, redis.Nil) {
		return time.Time{}, false
	}
	if err != nil {
		t.Fatalf("zscore: %v", err)
	}
	return time.UnixMicro(int64(score)), true
}

func TestRuntimeAliveSet_BeatReportsEdgeOnce(t *testing.T) {
	rdb := newRedisTestClient(t)
	set := NewRuntimeAliveSet(rdb)
	ctx := context.Background()

	first := set.Beat(ctx, "rt-1")
	if first.Err != nil || !first.Added {
		t.Fatalf("first beat = %+v, want added", first)
	}
	second := set.Beat(ctx, "rt-1")
	if second.Err != nil || second.Added {
		t.Fatalf("second beat = %+v, want steady (not added)", second)
	}
	if !second.At.After(first.At) {
		t.Fatalf("beat times not increasing: %s then %s", first.At, second.At)
	}
	if d := time.Since(second.At); d < -5*time.Second || d > 5*time.Second {
		t.Fatalf("beat time %s is not the Redis clock (now %s)", second.At, time.Now())
	}
	if at, ok := aliveScore(t, rdb, "rt-1"); !ok || !at.Equal(second.At) {
		t.Fatalf("stored score = %s/%v, want %s", at, ok, second.At)
	}
}

func TestRuntimeAliveSet_SweepRemovesOnlySilentMembers(t *testing.T) {
	rdb := newRedisTestClient(t)
	set := NewRuntimeAliveSet(rdb)
	ctx := context.Background()

	silentAt := seedAliveScore(t, rdb, "silent", 2*time.Minute)
	seedAliveScore(t, rdb, "fresh", 10*time.Second)

	sweep, err := set.Sweep(ctx, RuntimeAliveSweepOptions{TTL: RuntimeLivenessTTL, Limit: 100, BreakerWindow: time.Minute, BreakerRatio: 0.05, BreakerMin: 100})
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if sweep.BreakerTripped || len(sweep.Victims) != 1 || sweep.Victims[0].RuntimeID != "silent" {
		t.Fatalf("sweep = %+v, want only the silent member", sweep)
	}
	if got := sweep.Victims[0].At; got.UnixMicro() != silentAt.UnixMicro() {
		t.Fatalf("victim last beat = %s, want %s", got, silentAt)
	}
	if _, ok := aliveScore(t, rdb, "silent"); ok {
		t.Fatal("swept member is still in the set")
	}
	if _, ok := aliveScore(t, rdb, "fresh"); !ok {
		t.Fatal("fresh member was removed")
	}

	again, err := set.Sweep(ctx, RuntimeAliveSweepOptions{TTL: RuntimeLivenessTTL, Limit: 100, BreakerWindow: time.Minute, BreakerRatio: 0.05, BreakerMin: 100})
	if err != nil || len(again.Victims) != 0 {
		t.Fatalf("second sweep = %+v, %v; want nothing (a member is only reported once)", again, err)
	}
}

// TestRuntimeAliveSet_SweepBreakerHoldsRecentMassSilence: when many runtimes
// went silent within the breaker window, they are held; members silent for
// longer than the window are still removed, so the hold is bounded.
func TestRuntimeAliveSet_SweepBreakerHoldsRecentMassSilence(t *testing.T) {
	rdb := newRedisTestClient(t)
	set := NewRuntimeAliveSet(rdb)
	ctx := context.Background()
	opts := RuntimeAliveSweepOptions{TTL: RuntimeLivenessTTL, Limit: 100, BreakerWindow: time.Minute, BreakerRatio: 0.05, BreakerMin: 3}

	for i := range 5 {
		seedAliveScore(t, rdb, fmt.Sprintf("recent-%d", i), RuntimeLivenessTTL+20*time.Second)
	}
	seedAliveScore(t, rdb, "old", RuntimeLivenessTTL+5*time.Minute)
	for i := range 10 {
		seedAliveScore(t, rdb, fmt.Sprintf("fresh-%d", i), time.Second)
	}

	sweep, err := set.Sweep(ctx, opts)
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if !sweep.BreakerTripped || sweep.Stale != 6 || sweep.Total != 16 {
		t.Fatalf("sweep = %+v, want breaker tripped with 6 stale of 16", sweep)
	}
	if len(sweep.Victims) != 1 || sweep.Victims[0].RuntimeID != "old" {
		t.Fatalf("victims = %+v, want only the member older than the breaker window", sweep.Victims)
	}
	for i := range 5 {
		if _, ok := aliveScore(t, rdb, fmt.Sprintf("recent-%d", i)); !ok {
			t.Fatalf("recently silent member %d was evicted while the breaker was tripped", i)
		}
	}

	// Below the threshold the breaker stays closed and everything stale goes.
	opts.BreakerMin = 10
	sweep, err = set.Sweep(ctx, opts)
	if err != nil || sweep.BreakerTripped || len(sweep.Victims) != 5 {
		t.Fatalf("sweep below threshold = %+v, %v; want 5 victims, breaker closed", sweep, err)
	}
}

func TestRuntimeAliveSet_SeedRestoreScoresAndChecks(t *testing.T) {
	rdb := newRedisTestClient(t)
	set := NewRuntimeAliveSet(rdb)
	ctx := context.Background()

	oldAt := seedAliveScore(t, rdb, "existing", 2*time.Minute)
	added, err := set.Seed(ctx, []string{"existing", "missing"})
	if err != nil || added != 1 {
		t.Fatalf("Seed = %d, %v; want 1 added", added, err)
	}
	if at, _ := aliveScore(t, rdb, "existing"); at.UnixMicro() != oldAt.UnixMicro() {
		t.Fatalf("Seed overwrote an existing score: %s, want %s", at, oldAt)
	}
	if _, ok := aliveScore(t, rdb, "missing"); !ok {
		t.Fatal("Seed did not add the missing member")
	}

	// Restore never overwrites a member that beat again meanwhile.
	if err := set.Restore(ctx, []RuntimeAliveEntry{
		{RuntimeID: "existing", At: oldAt.Add(-time.Hour)},
		{RuntimeID: "restored", At: oldAt},
	}); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if at, _ := aliveScore(t, rdb, "existing"); at.UnixMicro() != oldAt.UnixMicro() {
		t.Fatalf("Restore overwrote an existing score: %s", at)
	}
	if at, ok := aliveScore(t, rdb, "restored"); !ok || at.UnixMicro() != oldAt.UnixMicro() {
		t.Fatalf("restored score = %s/%v, want %s", at, ok, oldAt)
	}

	scores, err := set.Scores(ctx, []string{"existing", "nope"})
	if err != nil || len(scores) != 1 || scores["existing"].UnixMicro() != oldAt.UnixMicro() {
		t.Fatalf("Scores = %v, %v", scores, err)
	}
	alive, err := set.AliveBatch(ctx, []string{"existing", "missing", "nope"}, RuntimeLivenessTTL)
	if err != nil || alive["existing"] || !alive["missing"] || alive["nope"] {
		t.Fatalf("AliveBatch = %v, %v; want only the freshly seeded member alive", alive, err)
	}
	stale, err := set.Stale(ctx, RuntimeLivenessTTL, 10)
	if err != nil || strings.Join(stale, ",") != "existing,restored" {
		t.Fatalf("Stale = %v, %v; want existing,restored", stale, err)
	}
	page, err := set.Page(ctx, 0, 1)
	if err != nil || len(page) != 2 {
		t.Fatalf("Page = %v, %v; want 2 members", page, err)
	}
	if err := set.Remove(ctx, "existing", "restored", "missing"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if n := rdb.ZCard(ctx, runtimeAliveSetKey).Val(); n != 0 {
		t.Fatalf("set size after Remove = %d, want 0", n)
	}

	first, err := set.TryReconcileLock(ctx, time.Minute)
	second, err2 := set.TryReconcileLock(ctx, time.Minute)
	if err != nil || err2 != nil || !first || second {
		t.Fatalf("TryReconcileLock = %v/%v then %v/%v; want exactly one holder", first, err, second, err2)
	}
}

// TestHeartbeatRedisPipeline_CarriesAliveBeat: the alive-set write rides the
// heartbeat's single pipelined round trip.
func TestHeartbeatRedisPipeline_CarriesAliveBeat(t *testing.T) {
	rdb := newRedisTestClient(t)
	recorder := &redisRoundTripRecorder{}
	rdb.AddHook(recorder)
	h := newRedisHeartbeatHandler(rdb, &recordingHeartbeatScheduler{})
	h.RuntimeAlive = NewRuntimeAliveSet(rdb)
	runtimeID := uuid.NewString()

	recorder.reset()
	if _, err := h.HandleDaemonWSHeartbeat(context.Background(), freshOnlineLeaseIdentity(runtimeID), runtimeID, protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID}); err != nil {
		t.Fatalf("HandleDaemonWSHeartbeat: %v", err)
	}
	singles, pipelines := recorder.snapshot()
	if len(singles) != 0 || len(pipelines) != 1 {
		t.Fatalf("Redis round trips: standalone=%v pipelines=%v, want exactly one pipeline", singles, pipelines)
	}
	if got, want := strings.Join(pipelines[0], ","), "set,eval,zcard,zcard,zcard,zcard"; got != want {
		t.Fatalf("pipelined commands = %s, want %s", got, want)
	}
	if _, ok := aliveScore(t, rdb, runtimeID); !ok {
		t.Fatal("heartbeat did not add the runtime to the alive set")
	}
}

// newRedisAuthorityHandler is a database-backed handler whose liveness is
// decided by the Redis alive set.
func newRedisAuthorityHandler(t *testing.T, rdb redis.UniversalClient) *Handler {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	h := newRedisHeartbeatHandler(rdb, &recordingHeartbeatScheduler{})
	h.Queries = testHandler.Queries
	h.Bus = events.New()
	h.RuntimeAlive = NewRuntimeAliveSet(rdb)
	h.RuntimeLivenessMode = RuntimeLivenessRedis
	return h
}

type runtimeRowLiveness struct {
	status   string
	lastSeen time.Time
}

func readRuntimeLiveness(t *testing.T, runtimeID string) runtimeRowLiveness {
	t.Helper()
	var row runtimeRowLiveness
	if err := testPool.QueryRow(context.Background(), `SELECT status, last_seen_at FROM agent_runtime WHERE id = $1`, runtimeID).Scan(&row.status, &row.lastSeen); err != nil {
		t.Fatalf("read runtime: %v", err)
	}
	return row
}

func heartbeatHTTPState(t *testing.T, h *Handler, runtimeID string) error {
	t.Helper()
	rt, err := h.Queries.GetAgentRuntime(context.Background(), parseUUID(runtimeID))
	if err != nil {
		t.Fatalf("load runtime: %v", err)
	}
	return h.recordHeartbeat(context.Background(), rt, h.runHeartbeatRedisRound(context.Background(), runtimeID, runtimeID))
}

// TestRedisLiveness_SteadyHeartbeatWritesOnlyEdges: with Redis as the
// authority, the first beat of a runtime writes the online edge stamped with
// the Redis time and every later beat leaves agent_runtime untouched.
func TestRedisLiveness_SteadyHeartbeatWritesOnlyEdges(t *testing.T) {
	rdb := newRedisTestClient(t)
	h := newRedisAuthorityHandler(t, rdb)
	runtimeID := dbfx.Runtime(t, "redis liveness steady", testutil.Cols{
		"status": "offline", "last_seen_at": testutil.Raw("now() - interval '10 minutes'"),
	})
	refreshes := 0
	h.Bus.Subscribe(protocol.EventDaemonRegister, func(events.Event) { refreshes++ })

	if err := heartbeatHTTPState(t, h, runtimeID); err != nil {
		t.Fatalf("first heartbeat: %v", err)
	}
	edge := readRuntimeLiveness(t, runtimeID)
	beatAt, ok := aliveScore(t, rdb, runtimeID)
	if !ok || edge.status != "online" || edge.lastSeen.UnixMicro() != beatAt.UnixMicro() {
		t.Fatalf("after first beat: row %+v, alive score %s/%v; want online stamped with the beat time", edge, beatAt, ok)
	}
	if refreshes != 1 {
		t.Fatalf("offline → online edge published %d refreshes, want 1", refreshes)
	}

	for range 3 {
		if err := heartbeatHTTPState(t, h, runtimeID); err != nil {
			t.Fatalf("steady heartbeat: %v", err)
		}
	}
	if steady := readRuntimeLiveness(t, runtimeID); steady != edge {
		t.Fatalf("steady heartbeats changed the row: %+v, want %+v", steady, edge)
	}
	if latest, _ := aliveScore(t, rdb, runtimeID); !latest.After(beatAt) {
		t.Fatal("steady heartbeats did not refresh the alive set")
	}
	if refreshes != 1 {
		t.Fatalf("steady heartbeats published refreshes: %d", refreshes)
	}
}

// TestRedisLiveness_OnlineEdgeLosesToLaterTransition: a row stamped after the
// beat (a later deregister) keeps its state, and the runtime is dropped from
// the alive set so its next beat redoes the edge.
func TestRedisLiveness_OnlineEdgeLosesToLaterTransition(t *testing.T) {
	rdb := newRedisTestClient(t)
	h := newRedisAuthorityHandler(t, rdb)
	runtimeID := dbfx.Runtime(t, "redis liveness lost edge", testutil.Cols{
		"status": "offline", "last_seen_at": testutil.Raw("now() + interval '1 hour'"),
	})
	before := readRuntimeLiveness(t, runtimeID)

	if err := heartbeatHTTPState(t, h, runtimeID); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if after := readRuntimeLiveness(t, runtimeID); after != before {
		t.Fatalf("stale online edge overwrote a later transition: %+v, want %+v", after, before)
	}
	if _, ok := aliveScore(t, rdb, runtimeID); ok {
		t.Fatal("runtime stayed in the alive set although the database is offline")
	}
}

// TestRedisLiveness_HeartbeatForDeletedRuntime reports the runtime gone and
// does not leave it in the alive set.
func TestRedisLiveness_HeartbeatForDeletedRuntime(t *testing.T) {
	rdb := newRedisTestClient(t)
	h := newRedisAuthorityHandler(t, rdb)
	runtimeID := uuid.NewString()
	lease := freshOnlineLeaseIdentity(runtimeID).RuntimeLeases[runtimeID]

	err := h.recordHeartbeatLease(context.Background(), runtimeID, lease, h.runHeartbeatRedisRound(context.Background(), runtimeID, runtimeID))
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("heartbeat for a deleted runtime: err = %v, want pgx.ErrNoRows", err)
	}
	if _, ok := aliveScore(t, rdb, runtimeID); ok {
		t.Fatal("deleted runtime stayed in the alive set")
	}
}

// TestRedisLiveness_FailStaticWhenRedisDown: a failing alive set writes no
// steady-state row, but still brings an offline runtime online.
func TestRedisLiveness_FailStaticWhenRedisDown(t *testing.T) {
	rdb := newRedisTestClient(t)
	h := newRedisAuthorityHandler(t, rdb)
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 100 * time.Millisecond})
	t.Cleanup(func() { dead.Close() })
	h.RuntimeAlive = NewRuntimeAliveSet(dead)

	onlineID := dbfx.Runtime(t, "redis liveness down online", testutil.Cols{
		"status": "online", "last_seen_at": testutil.Raw("now() - interval '1 day'"),
	})
	before := readRuntimeLiveness(t, onlineID)
	if err := heartbeatHTTPState(t, h, onlineID); err != nil {
		t.Fatalf("heartbeat (online): %v", err)
	}
	if after := readRuntimeLiveness(t, onlineID); after != before {
		t.Fatalf("Redis outage wrote a steady-state heartbeat: %+v, want %+v", after, before)
	}

	offlineID := dbfx.Runtime(t, "redis liveness down offline", testutil.Cols{
		"status": "offline", "last_seen_at": testutil.Raw("now() - interval '1 day'"),
	})
	if err := heartbeatHTTPState(t, h, offlineID); err != nil {
		t.Fatalf("heartbeat (offline): %v", err)
	}
	if got := readRuntimeLiveness(t, offlineID); got.status != "online" {
		t.Fatalf("reconnecting runtime during a Redis outage stayed %q, want online", got.status)
	}
}

// TestLegacyLiveness_KeepsAliveSetWarm: in legacy mode heartbeats still feed
// the alive set while the database path stays authoritative.
func TestLegacyLiveness_KeepsAliveSetWarm(t *testing.T) {
	rdb := newRedisTestClient(t)
	h := newRedisAuthorityHandler(t, rdb)
	h.RuntimeLivenessMode = RuntimeLivenessLegacy
	runtimeID := dbfx.Runtime(t, "legacy liveness warm", testutil.Cols{
		"status": "offline", "last_seen_at": testutil.Raw("now() - interval '10 minutes'"),
	})
	if err := heartbeatHTTPState(t, h, runtimeID); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if got := readRuntimeLiveness(t, runtimeID); got.status != "online" {
		t.Fatalf("legacy offline → online flip: status %q", got.status)
	}
	if _, ok := aliveScore(t, rdb, runtimeID); !ok {
		t.Fatal("legacy heartbeat did not feed the alive set")
	}
}

func TestOverlayRuntimeLastSeen(t *testing.T) {
	rdb := newRedisTestClient(t)
	h := &Handler{RuntimeAlive: NewRuntimeAliveSet(rdb)}
	onlineID, offlineID := uuid.NewString(), uuid.NewString()
	beatAt := seedAliveScore(t, rdb, onlineID, 5*time.Second)
	seedAliveScore(t, rdb, offlineID, 5*time.Second)
	old := "2026-01-01T00:00:00Z"
	resp := []AgentRuntimeResponse{
		{ID: onlineID, Status: "online", LastSeenAt: &old},
		{ID: offlineID, Status: "offline", LastSeenAt: &old},
	}
	h.overlayRuntimeLastSeen(context.Background(), resp)
	if resp[0].LastSeenAt == nil || *resp[0].LastSeenAt != beatAt.UTC().Format(time.RFC3339) && *resp[0].LastSeenAt != beatAt.Format(time.RFC3339) {
		t.Fatalf("online last_seen_at = %v, want the latest beat %s", resp[0].LastSeenAt, beatAt)
	}
	if *resp[1].LastSeenAt != old {
		t.Fatalf("offline last_seen_at = %s, want the database value", *resp[1].LastSeenAt)
	}
}
