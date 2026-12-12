package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	redismock "github.com/go-redis/redismock/v9"
	"github.com/redis/go-redis/v9"
)

const redisTestDB = 12

// newRedisTestClient connects to REDIS_TEST_URL, uses this package's logical
// test DB, flushes, and skips when unset so `go test ./...` works on a stock
// laptop without a Redis instance running.
func newRedisTestClient(t *testing.T) *redis.Client {
	t.Helper()
	url := os.Getenv("REDIS_TEST_URL")
	if url == "" {
		t.Skip("REDIS_TEST_URL not set")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatalf("parse REDIS_TEST_URL: %v", err)
	}
	opts.DB = redisTestDB
	rdb := redis.NewClient(opts)
	ctx := context.Background()
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Skipf("REDIS_TEST_URL unreachable: %v", err)
	}
	if err := rdb.FlushDB(ctx).Err(); err != nil {
		t.Fatalf("flushdb: %v", err)
	}
	t.Cleanup(func() {
		rdb.FlushDB(context.Background())
		rdb.Close()
	})
	return rdb
}

func TestEmptyClaimKeysRemainRollingDeploymentCompatible(t *testing.T) {
	const runtimeID = "runtime-a"
	if got, want := emptyClaimKey(runtimeID), "mul:claim:runtime:empty:runtime-a"; got != want {
		t.Fatalf("empty claim key = %q, want %q", got, want)
	}
	if got, want := emptyClaimVersion(runtimeID), "mul:claim:runtime:version:runtime-a"; got != want {
		t.Fatalf("empty claim version key = %q, want %q", got, want)
	}
}

func TestEmptyClaimCache_IsEmptyUsesClusterSafePipelinedGets(t *testing.T) {
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	c := NewEmptyClaimCache(rdb)

	mock.ExpectGet(emptyClaimKey("runtime-a")).SetVal("7")
	mock.ExpectGet(emptyClaimVersion("runtime-a")).SetVal("7")
	if !c.IsEmpty(context.Background(), "runtime-a") {
		t.Fatal("expected matching pipelined GET results to hit the cache")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEmptyClaimCache_NilSafe(t *testing.T) {
	var c *EmptyClaimCache // nil
	ctx := context.Background()

	if c.IsEmpty(ctx, "any-runtime") {
		t.Fatal("nil cache must report not-empty (cache miss)")
	}
	if v := c.CurrentVersion(ctx, "any-runtime"); v != 0 {
		t.Fatalf("nil cache CurrentVersion must be 0, got %d", v)
	}
	c.MarkEmpty(ctx, "any-runtime", 0)
	c.Bump(ctx, "any-runtime")
}

func TestNewEmptyClaimCache_NilRedisReturnsNil(t *testing.T) {
	if c := NewEmptyClaimCache(nil); c != nil {
		t.Fatalf("NewEmptyClaimCache(nil) must return nil, got %#v", c)
	}
}

func TestEmptyClaimCache_EmptyRuntimeIDIsNoOp(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewEmptyClaimCache(rdb)
	ctx := context.Background()

	c.MarkEmpty(ctx, "", 0)
	if c.IsEmpty(ctx, "") {
		t.Fatal("empty runtime ID must not hit cache")
	}
	c.Bump(ctx, "")
}

func TestEmptyClaimCache_MarkAndIsEmptyVersionMatched(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewEmptyClaimCache(rdb)
	ctx := context.Background()

	if c.IsEmpty(ctx, "rt-1") {
		t.Fatal("expected miss before mark")
	}
	v0 := c.CurrentVersion(ctx, "rt-1")
	c.MarkEmpty(ctx, "rt-1", v0)
	if !c.IsEmpty(ctx, "rt-1") {
		t.Fatal("expected hit when MarkEmpty version matches current")
	}
}

// TestEmptyClaimCache_BumpInvalidatesPriorMark is the core race-fix
// pin: an empty verdict written under v0 must be rejected once Bump
// advances the version to v1, even though the empty key itself still
// has TTL remaining.
func TestEmptyClaimCache_BumpInvalidatesPriorMark(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewEmptyClaimCache(rdb)
	ctx := context.Background()

	v0 := c.CurrentVersion(ctx, "rt-bump")
	c.MarkEmpty(ctx, "rt-bump", v0)
	if !c.IsEmpty(ctx, "rt-bump") {
		t.Fatal("precondition: empty verdict tagged with current version should hit")
	}

	c.Bump(ctx, "rt-bump")
	if c.IsEmpty(ctx, "rt-bump") {
		t.Fatal("Bump must invalidate the prior empty verdict")
	}
}

// TestEmptyClaimCache_StaleMarkRejected pins the GPT-Boy race: a slow
// claim reads version v0, the SELECT sees no rows, an enqueue Bumps
// to v1, then the slow claim writes MarkEmpty(v0). The next reader
// must NOT trust this verdict.
func TestEmptyClaimCache_StaleMarkRejected(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewEmptyClaimCache(rdb)
	ctx := context.Background()

	// Slow claim samples version BEFORE select.
	v0 := c.CurrentVersion(ctx, "rt-race")

	// Concurrent enqueue happens.
	c.Bump(ctx, "rt-race")

	// Slow claim writes its empty verdict tagged with the stale v0.
	c.MarkEmpty(ctx, "rt-race", v0)

	if c.IsEmpty(ctx, "rt-race") {
		t.Fatal("MarkEmpty written under a pre-Bump version must be rejected on read")
	}
}

func TestEmptyClaimCache_TTL(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewEmptyClaimCache(rdb)
	ctx := context.Background()

	c.MarkEmpty(ctx, "rt-ttl", 0)
	ttl, err := rdb.TTL(ctx, emptyClaimKey("rt-ttl")).Result()
	if err != nil {
		t.Fatalf("TTL: %v", err)
	}
	if ttl <= 0 || ttl > EmptyClaimCacheTTL+time.Second {
		t.Fatalf("unexpected empty-key TTL %v (want ~%v)", ttl, EmptyClaimCacheTTL)
	}
}

func TestEmptyClaimCache_RuntimeIsolation(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewEmptyClaimCache(rdb)
	ctx := context.Background()

	vA := c.CurrentVersion(ctx, "rt-A")
	c.MarkEmpty(ctx, "rt-A", vA)
	if c.IsEmpty(ctx, "rt-B") {
		t.Fatal("marking rt-A must not affect rt-B")
	}
	c.Bump(ctx, "rt-A")
	vB := c.CurrentVersion(ctx, "rt-B")
	c.MarkEmpty(ctx, "rt-B", vB)
	if c.IsEmpty(ctx, "rt-A") {
		t.Fatal("marking rt-B must not affect rt-A")
	}
}

// emptyClaimRoundTripRecorder is a go-redis hook that records every round
// trip touching an empty-claim key (a verdict or a version): one entry per
// standalone command, and one per pipeline listing its commands.
type emptyClaimRoundTripRecorder struct {
	mu        sync.Mutex
	singles   []string
	pipelines [][]string
}

func isEmptyClaimRedisKey(cmd redis.Cmder) bool {
	args := cmd.Args()
	if len(args) < 2 {
		return false
	}
	key := fmt.Sprint(args[1])
	return strings.HasPrefix(key, emptyClaimCachePrefix) || strings.HasPrefix(key, emptyClaimVersionPrefix)
}

func (r *emptyClaimRoundTripRecorder) DialHook(next redis.DialHook) redis.DialHook { return next }

func (r *emptyClaimRoundTripRecorder) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		if isEmptyClaimRedisKey(cmd) {
			r.mu.Lock()
			r.singles = append(r.singles, cmd.Name())
			r.mu.Unlock()
		}
		return next(ctx, cmd)
	}
}

func (r *emptyClaimRoundTripRecorder) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		names := make([]string, 0, len(cmds))
		for _, cmd := range cmds {
			if isEmptyClaimRedisKey(cmd) {
				names = append(names, cmd.Name())
			}
		}
		if len(names) > 0 {
			r.mu.Lock()
			r.pipelines = append(r.pipelines, names)
			r.mu.Unlock()
		}
		return next(ctx, cmds)
	}
}

func (r *emptyClaimRoundTripRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.singles = nil
	r.pipelines = nil
}

func (r *emptyClaimRoundTripRecorder) snapshot() (singles []string, pipelines [][]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.singles...), append([][]string(nil), r.pipelines...)
}

func newRecordedRedisTestClient(t *testing.T) (*redis.Client, *emptyClaimRoundTripRecorder) {
	t.Helper()
	rdb := newRedisTestClient(t)
	recorder := &emptyClaimRoundTripRecorder{}
	rdb.AddHook(recorder)
	return rdb, recorder
}

// TestEmptyClaimCache_ProbeReadsManyRuntimesInOneRoundTrip pins the batch
// probe: every runtime's verdict and version come back from one pipeline,
// with the same per-runtime answers IsEmpty and CurrentVersion give.
func TestEmptyClaimCache_ProbeReadsManyRuntimesInOneRoundTrip(t *testing.T) {
	rdb, recorder := newRecordedRedisTestClient(t)
	c := NewEmptyClaimCache(rdb)
	ctx := context.Background()

	// rt-hit: bumped once, then marked empty under the current version.
	c.Bump(ctx, "rt-hit")
	c.MarkEmpty(ctx, "rt-hit", 1)
	// rt-stale: marked empty under v0, then bumped to v1.
	c.MarkEmpty(ctx, "rt-stale", 0)
	c.Bump(ctx, "rt-stale")
	// rt-fresh: never bumped, marked empty under v0.
	c.MarkEmpty(ctx, "rt-fresh", 0)
	// rt-unknown: no keys at all.
	recorder.reset()

	ids := []string{"rt-hit", "", "rt-stale", "rt-fresh", "rt-unknown"}
	got := c.Probe(ctx, ids)
	want := []EmptyClaimProbe{
		{Empty: true, Version: 1},
		{},
		{Empty: false, Version: 1},
		{Empty: true, Version: 0},
		{Empty: false, Version: 0},
	}
	if len(got) != len(want) {
		t.Fatalf("Probe returned %d results, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("Probe(%q) = %+v, want %+v", ids[i], got[i], want[i])
		}
	}

	singles, pipelines := recorder.snapshot()
	if len(singles) != 0 {
		t.Fatalf("Probe issued standalone commands %v, want none", singles)
	}
	if len(pipelines) != 1 || len(pipelines[0]) != 8 {
		t.Fatalf("Probe round trips = %v, want one pipeline of 8 GETs", pipelines)
	}
	for _, name := range pipelines[0] {
		if name != "get" {
			t.Fatalf("Probe pipeline = %v, want only GETs", pipelines[0])
		}
	}
}

// TestEmptyClaimCache_MarkEmptyManyWritesInOneRoundTrip pins the batch write:
// every idle runtime's verdict and version TTL renewal go out on one pipeline,
// and the verdicts read back as empty.
func TestEmptyClaimCache_MarkEmptyManyWritesInOneRoundTrip(t *testing.T) {
	rdb, recorder := newRecordedRedisTestClient(t)
	c := NewEmptyClaimCache(rdb)
	ctx := context.Background()

	c.Bump(ctx, "rt-a")
	// Age rt-a's version so the renewal is observable.
	if err := rdb.Expire(ctx, emptyClaimVersion("rt-a"), time.Minute).Err(); err != nil {
		t.Fatalf("shorten version TTL: %v", err)
	}
	probes := c.Probe(ctx, []string{"rt-a", "rt-b"})
	recorder.reset()

	c.MarkEmptyMany(ctx, map[string]int64{
		"rt-a": probes[0].Version,
		"rt-b": probes[1].Version,
		"":     7,
	})

	singles, pipelines := recorder.snapshot()
	if len(singles) != 0 {
		t.Fatalf("MarkEmptyMany issued standalone commands %v, want none", singles)
	}
	if len(pipelines) != 1 || len(pipelines[0]) != 4 {
		t.Fatalf("MarkEmptyMany round trips = %v, want one pipeline of SET+EXPIRE per runtime", pipelines)
	}
	if !c.IsEmpty(ctx, "rt-a") || !c.IsEmpty(ctx, "rt-b") {
		t.Fatal("verdicts written by MarkEmptyMany must read back as empty")
	}
	ttl, err := rdb.TTL(ctx, emptyClaimVersion("rt-a")).Result()
	if err != nil {
		t.Fatalf("version TTL: %v", err)
	}
	if ttl <= time.Hour {
		t.Fatalf("version TTL after MarkEmptyMany = %v, want it renewed to ~%v", ttl, emptyClaimVersionTTL)
	}
	if exists, err := rdb.Exists(ctx, emptyClaimVersion("rt-b")).Result(); err != nil || exists != 0 {
		t.Fatalf("renewal must not create a version key for a never-bumped runtime (exists=%d, err=%v)", exists, err)
	}
}

// TestEmptyClaimCache_ProbeRedisErrorMisses pins the fallback: a failed
// pipeline reads as a miss with version 0 for every runtime, which sends
// the claim to the DB.
func TestEmptyClaimCache_ProbeRedisErrorMisses(t *testing.T) {
	rdb, mock := redismock.NewClientMock()
	t.Cleanup(func() { _ = rdb.Close() })
	c := NewEmptyClaimCache(rdb)

	mock.ExpectGet(emptyClaimKey("runtime-a")).SetVal("3")
	mock.ExpectGet(emptyClaimVersion("runtime-a")).SetErr(errors.New("connection reset"))
	mock.ExpectGet(emptyClaimKey("runtime-b")).SetErr(errors.New("connection reset"))
	mock.ExpectGet(emptyClaimVersion("runtime-b")).SetVal("3")

	got := c.Probe(context.Background(), []string{"runtime-a", "runtime-b"})
	for i, probe := range got {
		if probe.Empty {
			t.Errorf("probe %d hit the cache despite a Redis error: %+v", i, probe)
		}
	}
	if got[0].Version != 0 {
		t.Errorf("runtime-a version = %d, want 0 when its version read failed", got[0].Version)
	}
}
