package service

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/multica-ai/multica/server/internal/redisresilience"
	"github.com/redis/go-redis/v9"
)

// emptyClaimCacheKey holds a "no queued task" verdict tagged with the
// per-runtime version it was observed under. emptyClaimVersionKey is
// the per-runtime monotonic counter that any enqueue path bumps. The
// verdict is trusted only when its value equals the current version,
// which closes the race where a slow claim writes an empty verdict
// AFTER an enqueue has already invalidated it:
//
//	T1 claim:   v0 := GET version
//	            SELECT ... -> empty
//	            (slow, e.g. GC pause)
//	T2 enqueue: INSERT row
//	            INCR version  (-> v1)
//	            wakeup
//	T1 claim:   SET empty = v0
//	T3 claim:   v1' := GET version (== v1)
//	            GET empty (== v0) -> v0 != v1, treat as miss -> SELECT
//
// Without the version tag T3 would have hit the stale empty key and
// the just-queued task would sit idle until the empty key's TTL
// expired. With it, the only window left is one extra DB SELECT per
// runtime per concurrent enqueue, never a stalled task.
const (
	emptyClaimCachePrefix   = "mul:claim:runtime:empty:"
	emptyClaimVersionPrefix = "mul:claim:runtime:version:"
)

// EmptyClaimCacheTTL bounds how long a cached "no queued task" verdict
// stays believable. Enqueue invalidates the verdict by bumping the
// per-runtime version before waking the daemon, so a longer TTL keeps
// the steady-state idle poll path off Postgres. The TTL remains the
// safety net for a missed invalidation, e.g. a transient Redis failure
// during Bump.
const EmptyClaimCacheTTL = 3 * time.Minute

// emptyClaimVersionTTL keeps the version counter alive long enough that
// a rarely-polled runtime doesn't reset to 0 between an enqueue's
// INCR and the next claim's GET (which would let a stale tagged
// empty key suddenly look valid again). Sliding TTL is renewed on
// every Bump and every MarkEmpty, so a runtime that keeps polling idle
// keeps its counter.
const emptyClaimVersionTTL = 24 * time.Hour

// emptyClaimRedisTimeout caps every Redis call from this cache. Enqueue
// paths use a background context so the cache outlives the request,
// but a wedged Redis must not stall enqueue indefinitely — bound the
// blast radius and degrade to "no cache" instead.
const emptyClaimRedisTimeout = 250 * time.Millisecond

// EmptyClaimCache caches "this runtime currently has no queued task"
// so the daemon's poll-based claim path can short-circuit before
// hitting Postgres. Only the negative result is cached; positive
// results always re-check the DB so concurrent claimers race fairly
// in `ClaimAgentTask`'s `FOR UPDATE SKIP LOCKED`.
//
// The cache is invalidated synchronously on every enqueue (see
// TaskService.notifyTaskAvailable). A nil *EmptyClaimCache is safe to
// use — every method becomes a no-op or reports a cache miss, so
// single-node dev / tests with no REDIS_URL degrade cleanly to direct
// DB lookups.
type EmptyClaimCache struct {
	rdb     redis.UniversalClient
	breaker *redisresilience.CircuitBreaker
}

// NewEmptyClaimCache returns a cache backed by rdb. Pass nil to
// disable caching; the returned *EmptyClaimCache is safe to call but
// never hits Redis.
func NewEmptyClaimCache(rdb redis.UniversalClient) *EmptyClaimCache {
	if rdb == nil {
		return nil
	}
	return &EmptyClaimCache{rdb: rdb, breaker: redisresilience.DefaultCacheBreaker()}
}

func emptyClaimKey(runtimeID string) string     { return emptyClaimCachePrefix + runtimeID }
func emptyClaimVersion(runtimeID string) string { return emptyClaimVersionPrefix + runtimeID }

func (c *EmptyClaimCache) bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, emptyClaimRedisTimeout)
}

// CurrentVersion is Probe for a single runtime's invalidation version.
// Callers MUST read it BEFORE the DB SELECT they are about to cache, then
// pass it back to MarkEmpty so a concurrent Bump invalidates the would-be
// cache write. Returns 0 (treated as "unknown") on cache miss or any Redis
// error — the caller falls through to the DB path.
func (c *EmptyClaimCache) CurrentVersion(ctx context.Context, runtimeID string) int64 {
	return c.Probe(ctx, []string{runtimeID})[0].Version
}

// EmptyClaimProbe is what Probe read for one runtime.
type EmptyClaimProbe struct {
	// Empty is true only when (a) an empty verdict is cached AND (b) it
	// carries the runtime's current version. A stale verdict written
	// before a concurrent Bump reads as false so the caller falls through
	// to the DB.
	Empty bool
	// Version is the runtime's current invalidation version, 0 when no
	// enqueue has bumped it or on any Redis error. It is read before the
	// caller's DB SELECT, so it is the value to pass to MarkEmpty /
	// MarkEmptyMany when that SELECT finds the runtime idle.
	Version int64
}

// Probe reads the empty verdict and the invalidation version of every
// runtime in runtimeIDs on one pipelined round trip. The result is
// index-aligned with runtimeIDs; an empty runtime ID, a nil cache, or a
// Redis error reads as a miss with version 0, which sends the caller to
// the DB.
//
// A claim that covers several runtimes (the daemon's batch claim) must
// probe them together: one round trip per runtime is what this replaces.
func (c *EmptyClaimCache) Probe(ctx context.Context, runtimeIDs []string) []EmptyClaimProbe {
	probes := make([]EmptyClaimProbe, len(runtimeIDs))
	if c == nil || len(runtimeIDs) == 0 {
		return probes
	}
	allowed, isProbe := redisresilience.AllowDegradable(ctx, c.breaker)
	if !allowed {
		return probes
	}
	type probeCmds struct {
		empty, version *redis.StringCmd
	}
	cmds := make([]probeCmds, len(runtimeIDs))
	bctx, cancel := c.bounded(ctx)
	defer cancel()
	// Keep the established key names so old and new replicas exchange the same
	// invalidation signal during rolling deploys. They land in different Redis
	// Cluster slots, so issue plain GETs in one pipeline instead of using MGET;
	// a cluster client splits the pipeline per node. An atomic snapshot is
	// unnecessary: versions only increase, and enqueue completes Bump before
	// waking the daemon. A claim triggered by that wakeup therefore observes
	// the new version regardless of GET execution order.
	pipe := c.rdb.Pipeline()
	queued := false
	for i, runtimeID := range runtimeIDs {
		if runtimeID == "" {
			continue
		}
		cmds[i] = probeCmds{
			empty:   pipe.Get(bctx, emptyClaimKey(runtimeID)),
			version: pipe.Get(bctx, emptyClaimVersion(runtimeID)),
		}
		queued = true
	}
	if !queued {
		if isProbe {
			c.breaker.ReleaseProbe()
		}
		return probes
	}
	// Exec reports the first failed command, and a missing key (redis.Nil)
	// counts as one. Anything else (a connection error, a timeout) leaves the
	// whole probe unknown: every runtime falls back to the DB.
	if _, err := pipe.Exec(bctx); err != nil && !errors.Is(err, redis.Nil) {
		redisresilience.Observe(ctx, c.breaker, isProbe, err)
		redisresilience.DefaultLogLimiter().Warn("empty_claim_cache:probe", "empty_claim_cache: probe failed; falling back to DB", "error", err, "runtimes", len(runtimeIDs))
		return probes
	}

	var probeErr error
	for i, cmd := range cmds {
		if cmd.empty == nil {
			continue
		}
		// A missing version key means "no enqueue has ever bumped this
		// runtime", which is logically version 0. A verdict written with
		// v=0 must match it, otherwise the fast path would never trigger
		// for fresh runtimes.
		curVer, err := cmd.version.Result()
		switch {
		case errors.Is(err, redis.Nil):
			curVer = "0"
		case err != nil:
			probeErr = err
			continue
		default:
			version, parseErr := strconv.ParseInt(curVer, 10, 64)
			if parseErr != nil {
				probeErr = parseErr
				continue
			}
			probes[i].Version = version
		}
		emptyVer, err := cmd.empty.Result()
		if err != nil {
			if !errors.Is(err, redis.Nil) {
				probeErr = err
			}
			continue
		}
		probes[i].Empty = emptyVer == curVer
	}
	redisresilience.Observe(ctx, c.breaker, isProbe, probeErr)
	if probeErr != nil {
		redisresilience.DefaultLogLimiter().Warn("empty_claim_cache:probe", "empty_claim_cache: probe failed; falling back to DB", "error", probeErr, "runtimes", len(runtimeIDs))
	}
	return probes
}

// IsEmpty is Probe for a single runtime: true only when a cached empty
// verdict carries the runtime's current version.
func (c *EmptyClaimCache) IsEmpty(ctx context.Context, runtimeID string) bool {
	return c.Probe(ctx, []string{runtimeID})[0].Empty
}

// MarkEmpty stores the empty verdict tagged with observedVersion. The
// verdict is later trusted only if observedVersion still equals the
// current version (see Probe). Pass the version read BEFORE the SELECT
// that confirmed the runtime was empty; a concurrent Bump between the
// two will make the next reader reject this entry, forcing a fresh DB
// check.
//
// Errors are logged and swallowed — a cache write failure is not a
// request failure.
func (c *EmptyClaimCache) MarkEmpty(ctx context.Context, runtimeID string, observedVersion int64) {
	c.MarkEmptyMany(ctx, map[string]int64{runtimeID: observedVersion})
}

// MarkEmptyMany is MarkEmpty for every runtime in observedVersions
// (runtime ID -> version read before the SELECT), on one pipelined round
// trip. It also renews each runtime's version TTL, so a runtime that
// keeps polling idle never lets its counter expire and reset to 0.
func (c *EmptyClaimCache) MarkEmptyMany(ctx context.Context, observedVersions map[string]int64) {
	if c == nil || len(observedVersions) == 0 {
		return
	}
	allowed, isProbe := redisresilience.AllowDegradable(ctx, c.breaker)
	if !allowed {
		return
	}
	bctx, cancel := c.bounded(ctx)
	defer cancel()
	pipe := c.rdb.Pipeline()
	queued := false
	for runtimeID, observedVersion := range observedVersions {
		if runtimeID == "" {
			continue
		}
		pipe.Set(bctx, emptyClaimKey(runtimeID), strconv.FormatInt(observedVersion, 10), EmptyClaimCacheTTL)
		// EXPIRE on a missing version key is a no-op: nothing to renew.
		pipe.Expire(bctx, emptyClaimVersion(runtimeID), emptyClaimVersionTTL)
		queued = true
	}
	if !queued {
		if isProbe {
			c.breaker.ReleaseProbe()
		}
		return
	}
	_, err := pipe.Exec(bctx)
	redisresilience.Observe(ctx, c.breaker, isProbe, err)
	if err != nil {
		redisresilience.DefaultLogLimiter().Warn("empty_claim_cache:set", "empty_claim_cache: set failed", "error", err, "runtimes", len(observedVersions))
	}
}

// Bump increments the runtime's invalidation version. Called from
// every enqueue path BEFORE the daemon WS wakeup so any verdict
// written under the previous version is rejected on the next read,
// without needing a separate DEL on the empty key.
//
// Errors are logged and swallowed — a Redis hiccup must not stop a
// legitimate enqueue. The empty key still expires on its own TTL so
// the worst-case stall is bounded.
func (c *EmptyClaimCache) Bump(ctx context.Context, runtimeID string) {
	if c == nil || runtimeID == "" {
		return
	}
	bctx, cancel := c.bounded(ctx)
	defer cancel()
	pipe := c.rdb.Pipeline()
	pipe.Incr(bctx, emptyClaimVersion(runtimeID))
	pipe.Expire(bctx, emptyClaimVersion(runtimeID), emptyClaimVersionTTL)
	_, err := pipe.Exec(bctx)
	redisresilience.Observe(ctx, c.breaker, false, err)
	if err != nil {
		redisresilience.DefaultLogLimiter().Warn("empty_claim_cache:bump", "empty_claim_cache: bump failed; entry will expire on TTL", "error", err)
	}
}
