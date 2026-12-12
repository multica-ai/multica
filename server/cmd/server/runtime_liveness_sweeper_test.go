package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/redis/go-redis/v9"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// livenessRedisTestDB is this package's private Redis database; other
// packages' tests flush their own (11-15) and may run concurrently.
const livenessRedisTestDB = 10

// aliveSetKey mirrors handler.runtimeAliveSetKey for direct fixture writes.
const aliveSetKey = "mul:runtime:alive"

func newLivenessRedisTestClient(t *testing.T) *redis.Client {
	t.Helper()
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL not set")
	}
	if testPool == nil {
		t.Skip("no database connection")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatalf("parse REDIS_TEST_URL: %v", err)
	}
	opts.DB = livenessRedisTestDB
	rdb := redis.NewClient(opts)
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		t.Skipf("REDIS_TEST_URL unreachable: %v", err)
	}
	if err := rdb.FlushDB(context.Background()).Err(); err != nil {
		t.Fatalf("flushdb: %v", err)
	}
	t.Cleanup(func() {
		rdb.FlushDB(context.Background())
		rdb.Close()
	})
	return rdb
}

// insertLivenessRuntime creates a runtime in the test workspace with the given
// status and last_seen_at offset (negative = past).
func insertLivenessRuntime(t *testing.T, status string, lastSeen time.Duration) string {
	t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO agent_runtime (workspace_id, daemon_id, name, runtime_mode, provider, status, visibility, last_seen_at)
		VALUES ($1, $2, 'liveness test', 'local', 'multica_daemon', $3, 'public', now() + make_interval(secs => $4))
		RETURNING id
	`, testWorkspaceID, "liveness-"+uuid.NewString(), status, lastSeen.Seconds()).Scan(&id); err != nil {
		t.Fatalf("insert runtime: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE id = $1`, id)
	})
	return id
}

func setAliveScore(t *testing.T, rdb *redis.Client, id string, ago time.Duration) time.Time {
	t.Helper()
	at := time.Now().Add(-ago)
	if err := rdb.ZAdd(context.Background(), aliveSetKey, redis.Z{Score: float64(at.UnixMicro()), Member: id}).Err(); err != nil {
		t.Fatalf("zadd: %v", err)
	}
	return at
}

func inAliveSet(t *testing.T, rdb *redis.Client, id string) bool {
	t.Helper()
	_, err := rdb.ZScore(context.Background(), aliveSetKey, id).Result()
	if errors.Is(err, redis.Nil) {
		return false
	}
	if err != nil {
		t.Fatalf("zscore: %v", err)
	}
	return true
}

func runtimeLiveness(t *testing.T, id string) (string, time.Time) {
	t.Helper()
	var status string
	var lastSeen time.Time
	if err := testPool.QueryRow(context.Background(), `SELECT status, last_seen_at FROM agent_runtime WHERE id = $1`, id).Scan(&status, &lastSeen); err != nil {
		t.Fatalf("read runtime: %v", err)
	}
	return status, lastSeen
}

// TestAliveSetSweep_WritesOfflineEdgeWithLastBeat: a runtime that stopped
// beating goes offline stamped with the Redis time of its last beat, and a
// runtime whose row was stamped by a later online edge (a revival that landed
// first) keeps its state — the version check.
func TestAliveSetSweep_WritesOfflineEdgeWithLastBeat(t *testing.T) {
	rdb := newLivenessRedisTestClient(t)
	live := runtimeLivenessSweep{legacy: handler.NewRedisLivenessStore(rdb), alive: handler.NewRuntimeAliveSet(rdb), mode: handler.RuntimeLivenessRedis}
	queries := db.New(testPool)

	silent := insertLivenessRuntime(t, "online", -24*time.Hour)
	lastBeat := setAliveScore(t, rdb, silent, 2*time.Minute)
	revived := insertLivenessRuntime(t, "online", 0)
	setAliveScore(t, rdb, revived, 5*time.Minute)
	fresh := insertLivenessRuntime(t, "online", -24*time.Hour)
	setAliveScore(t, rdb, fresh, time.Second)

	bus := events.New()
	refreshes := 0
	bus.Subscribe(protocol.EventDaemonRegister, func(events.Event) { refreshes++ })

	stats := sweepStaleRuntimes(context.Background(), queries, live, nil, bus)
	if stats.changed < 1 {
		t.Fatalf("sweep stats = %+v, want the silent runtime taken offline", stats)
	}
	status, seen := runtimeLiveness(t, silent)
	if status != "offline" || seen.UnixMicro() != lastBeat.UnixMicro() {
		t.Fatalf("silent runtime = %s @ %s, want offline stamped with its last beat %s", status, seen, lastBeat)
	}
	if status, _ := runtimeLiveness(t, revived); status != "online" {
		t.Fatalf("revived runtime = %s, want online (a later online edge wins)", status)
	}
	if status, _ := runtimeLiveness(t, fresh); status != "online" || !inAliveSet(t, rdb, fresh) {
		t.Fatalf("fresh runtime = %s, want online and still in the set", status)
	}
	if inAliveSet(t, rdb, silent) || inAliveSet(t, rdb, revived) {
		t.Fatal("swept runtimes are still in the alive set")
	}
	if refreshes == 0 {
		t.Fatal("offline edge published no runtime refresh")
	}
}

// TestAliveSetSweep_RedisDownTakesNobodyOffline is fail-static: no Redis
// answer, no eviction.
func TestAliveSetSweep_RedisDownTakesNobodyOffline(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	dead := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1, DialTimeout: 100 * time.Millisecond})
	t.Cleanup(func() { dead.Close() })
	live := runtimeLivenessSweep{legacy: handler.NewNoopLivenessStore(), alive: handler.NewRuntimeAliveSet(dead), mode: handler.RuntimeLivenessRedis}
	silent := insertLivenessRuntime(t, "online", -24*time.Hour)

	stats := sweepStaleRuntimes(context.Background(), db.New(testPool), live, nil, events.New())
	if stats.changed != 0 {
		t.Fatalf("sweep with Redis down changed %d rows, want 0", stats.changed)
	}
	if status, _ := runtimeLiveness(t, silent); status != "online" {
		t.Fatalf("runtime = %s during a Redis outage, want online", status)
	}
}

// TestReconcileRuntimeLiveness repairs both directions by changing Redis only.
func TestReconcileRuntimeLiveness(t *testing.T) {
	rdb := newLivenessRedisTestClient(t)
	alive := handler.NewRuntimeAliveSet(rdb)
	queries := db.New(testPool)

	missing := insertLivenessRuntime(t, "online", -time.Hour)  // online, not in the set
	kept := insertLivenessRuntime(t, "online", -time.Hour)     // online, in the set
	keptAt := setAliveScore(t, rdb, kept, 10*time.Second)      //
	offline := insertLivenessRuntime(t, "offline", -time.Hour) // offline, in the set
	setAliveScore(t, rdb, offline, 10*time.Second)             //
	deleted := uuid.NewString()                                // no row, in the set
	setAliveScore(t, rdb, deleted, 10*time.Second)             //
	_ = rdb.ZAdd(context.Background(), aliveSetKey, redis.Z{Score: 1, Member: "not-a-uuid"}).Err()

	reconcileRuntimeLiveness(context.Background(), queries, alive, nil)

	if !inAliveSet(t, rdb, missing) {
		t.Fatal("online runtime missing from the set was not seeded")
	}
	if score, err := rdb.ZScore(context.Background(), aliveSetKey, kept).Result(); err != nil || int64(score) != keptAt.UnixMicro() {
		t.Fatalf("existing member score changed: %v, %v", score, err)
	}
	for name, id := range map[string]string{"offline": offline, "deleted": deleted, "garbage": "not-a-uuid"} {
		if inAliveSet(t, rdb, id) {
			t.Fatalf("%s member was not dropped", name)
		}
	}
	if status, _ := runtimeLiveness(t, offline); status != "offline" {
		t.Fatalf("reconciliation changed the database: offline runtime is %s", status)
	}
}

// TestLegacySweep_PrunesAliveSet: in legacy mode the database decides; the
// runtimes it takes offline leave the alive set, and silent members the
// database already has offline are pruned by the shadow pass. The helpers are
// called directly: a full legacy sweep would act on every stale runtime in
// the shared test database.
func TestLegacySweep_PrunesAliveSet(t *testing.T) {
	rdb := newLivenessRedisTestClient(t)
	live := runtimeLivenessSweep{legacy: handler.NewRedisLivenessStore(rdb), alive: handler.NewRuntimeAliveSet(rdb), mode: handler.RuntimeLivenessLegacy}
	ctx := context.Background()

	swept := insertLivenessRuntime(t, "offline", -10*time.Minute) // just taken offline by the legacy sweep
	setAliveScore(t, rdb, swept, 5*time.Second)                   // the alive set disagrees (legacy-only)
	stillOnline := insertLivenessRuntime(t, "online", -time.Hour)
	setAliveScore(t, rdb, stillOnline, 10*time.Minute) // silent, database still online (redis-only)
	goneOffline := insertLivenessRuntime(t, "offline", -time.Hour)
	setAliveScore(t, rdb, goneOffline, 10*time.Minute) // silent and already offline

	sweptID, _ := uuid.Parse(swept)
	rows := []runtimeOfflineTransition{{ID: pgUUID(sweptID)}}
	shadowCompareAliveSet(ctx, db.New(testPool), live, nil, rows)
	forgetSweptRuntimes(ctx, live, rows)

	if inAliveSet(t, rdb, swept) {
		t.Fatal("runtime taken offline by the legacy sweep stayed in the alive set")
	}
	if inAliveSet(t, rdb, goneOffline) {
		t.Fatal("shadow pass did not prune a silent member the database has offline")
	}
	if !inAliveSet(t, rdb, stillOnline) {
		t.Fatal("shadow pass removed a member the database still has online; it must only measure")
	}
	if status, _ := runtimeLiveness(t, stillOnline); status != "online" {
		t.Fatalf("shadow pass changed the database: %s", status)
	}
}

func pgUUID(id uuid.UUID) pgtype.UUID { return pgtype.UUID{Bytes: id, Valid: true} }
