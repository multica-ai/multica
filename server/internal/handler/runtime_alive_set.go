package handler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Runtime liveness in Redis (MUL-10946).
//
// One sorted set holds every runtime that is heartbeating: the member is the
// runtime ID and the score is the Redis TIME of its latest beat, in
// microseconds. A runtime is alive while its score is younger than
// runtimeLivenessTTL. Every script touches only this one key, so it works
// unchanged under REDIS_CLUSTER_MODE=true, and all timestamps come from the
// Redis clock so API replicas with skewed clocks agree.
//
// With RUNTIME_LIVENESS_MODE=redis the set is the only liveness authority:
// steady heartbeats write nothing to PostgreSQL, and agent_runtime is written
// only on online/offline edges. Each edge write carries the Redis timestamp in
// last_seen_at, and the database only accepts a newer one, so a sweeper's
// offline write and a revived runtime's online write converge on the latest
// transition whatever order they land in. When Redis and the database
// disagree, only Redis is changed, so the normal heartbeat or sweeper path
// redoes the database write.
//
// In the default legacy mode the set is maintained alongside the existing
// per-runtime liveness key so it is warm when the mode is switched, and the
// legacy sweeper compares its decisions against it (shadow metrics).

// RuntimeLivenessMode selects which component decides runtime liveness.
type RuntimeLivenessMode string

const (
	// RuntimeLivenessLegacy keeps heartbeats flushing agent_runtime.last_seen_at
	// and the sweeper deciding from the database stale window.
	RuntimeLivenessLegacy RuntimeLivenessMode = "legacy"
	// RuntimeLivenessRedis makes the Redis alive set the only authority;
	// agent_runtime is written on online/offline edges only.
	RuntimeLivenessRedis RuntimeLivenessMode = "redis"
)

// RuntimeLivenessModeEnv names the environment variable that selects the mode.
const RuntimeLivenessModeEnv = "RUNTIME_LIVENESS_MODE"

// ParseRuntimeLivenessMode accepts "", "legacy" and "redis" (case-insensitive).
func ParseRuntimeLivenessMode(value string) (RuntimeLivenessMode, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", string(RuntimeLivenessLegacy):
		return RuntimeLivenessLegacy, nil
	case string(RuntimeLivenessRedis):
		return RuntimeLivenessRedis, nil
	default:
		return RuntimeLivenessLegacy, fmt.Errorf("unknown %s %q (want legacy or redis)", RuntimeLivenessModeEnv, value)
	}
}

// RuntimeLivenessModeFromEnv reads RuntimeLivenessModeEnv. An invalid value
// falls back to legacy and is returned as an error for the caller to log.
func RuntimeLivenessModeFromEnv() (RuntimeLivenessMode, error) {
	return ParseRuntimeLivenessMode(os.Getenv(RuntimeLivenessModeEnv))
}

const (
	runtimeAliveSetKey        = "mul:runtime:alive"
	runtimeAliveReconcileLock = "mul:runtime:alive:reconcile_lock"
	// runtimeAlivePageSize caps the members one Redis command or script
	// carries. A reconcile after Redis lost its data, or a large legacy sweep,
	// can pass the whole fleet; one unbounded call would hold the Redis main
	// thread for over 100ms at 65k runtimes.
	runtimeAlivePageSize = 1000
)

// RuntimeAliveCompensationTimeout bounds the Redis write that undoes an alive
// set change after the matching database write failed. That write most often
// fails because the caller's context expired, so the compensation runs on a
// context detached from it.
const RuntimeAliveCompensationTimeout = 2 * time.Second

// forEachRuntimeAlivePage calls fn on consecutive slices of at most
// runtimeAlivePageSize IDs and stops at the first error.
func forEachRuntimeAlivePage(ids []string, fn func(page []string) error) error {
	for start := 0; start < len(ids); start += runtimeAlivePageSize {
		if err := fn(ids[start:min(start+runtimeAlivePageSize, len(ids))]); err != nil {
			return err
		}
	}
	return nil
}

// runtimeAliveBeatScript records a beat and reports whether the runtime was
// absent before it (newly online, revived after being swept, or Redis lost
// its data): {added, now_us}.
var runtimeAliveBeatScript = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local added = redis.call('ZADD', KEYS[1], now, ARGV[1])
return {added, now}
`)

// runtimeAliveSweepScript atomically removes members whose last beat is older
// than the TTL and returns them with their scores, so concurrent sweepers on
// every replica never process the same runtime twice. Reply:
// {breaker_tripped, stale_count, total_count, now_us, member1, score1, ...}.
//
// Circuit breaker: when the members that went stale within the last breaker
// window exceed both breaker_min and breaker_ratio of the set, the runtimes
// probably did not all die at once — heartbeats stopped reaching Redis or its
// clock jumped. Those recent members are kept; only members older than the
// window are removed. Because the window slides, a real mass outage is held
// for at most one window before it is processed.
//
// ARGV: ttl_us, limit, breaker_window_us, breaker_ratio, breaker_min.
var runtimeAliveSweepScript = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local cutoff = now - tonumber(ARGV[1])
local cutoffArg = string.format('(%.0f', cutoff)
local stale = redis.call('ZCOUNT', KEYS[1], '-inf', cutoffArg)
if stale == 0 then
  return {0, 0, 0, now}
end
local total = redis.call('ZCARD', KEYS[1])
local windowStart = cutoff - tonumber(ARGV[3])
local recent = redis.call('ZCOUNT', KEYS[1], string.format('%.0f', windowStart), cutoffArg)
local tripped = 0
local upper = cutoffArg
if recent > tonumber(ARGV[5]) and recent > total * tonumber(ARGV[4]) then
  tripped = 1
  upper = string.format('(%.0f', windowStart)
end
local victims = redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', upper, 'WITHSCORES', 'LIMIT', 0, tonumber(ARGV[2]))
for i = 1, #victims, 2 do
  redis.call('ZREM', KEYS[1], victims[i])
end
local out = {tripped, stale, total, now}
for i = 1, #victims do
  out[#out + 1] = victims[i]
end
return out
`)

// runtimeAliveSeedScript adds members that are missing with the current
// Redis time, giving each one TTL to prove it is alive. Existing members are
// left untouched. Returns how many were added.
var runtimeAliveSeedScript = redis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local added = 0
for i = 1, #ARGV do
  added = added + redis.call('ZADD', KEYS[1], 'NX', now, ARGV[i])
end
return added
`)

// runtimeAliveCheckScript reports, for each runtime, whether its score is
// younger than ttl_us by the Redis clock. ARGV: ttl_us, id1, id2, ...
var runtimeAliveCheckScript = redis.NewScript(`
local t = redis.call('TIME')
local cutoff = tonumber(t[1]) * 1000000 + tonumber(t[2]) - tonumber(ARGV[1])
local out = {}
for i = 2, #ARGV do
  local score = redis.call('ZSCORE', KEYS[1], ARGV[i])
  if score and tonumber(score) >= cutoff then
    out[#out + 1] = 1
  else
    out[#out + 1] = 0
  end
end
return out
`)

// runtimeAliveStaleScript lists, without removing, members whose score is
// older than older_than_us by the Redis clock. ARGV: older_than_us, limit.
var runtimeAliveStaleScript = redis.NewScript(`
local t = redis.call('TIME')
local cutoff = tonumber(t[1]) * 1000000 + tonumber(t[2]) - tonumber(ARGV[1])
return redis.call('ZRANGEBYSCORE', KEYS[1], '-inf', string.format('(%.0f', cutoff), 'LIMIT', 0, tonumber(ARGV[2]))
`)

// RuntimeAliveSet is the Redis sorted set of heartbeating runtimes.
type RuntimeAliveSet struct {
	rdb redis.UniversalClient
}

// NewRuntimeAliveSet wraps rdb. A nil client yields an unavailable set whose
// methods are no-ops.
func NewRuntimeAliveSet(rdb redis.UniversalClient) *RuntimeAliveSet {
	return &RuntimeAliveSet{rdb: rdb}
}

// Available reports whether the set is backed by Redis.
func (s *RuntimeAliveSet) Available() bool { return s != nil && s.rdb != nil }

// RuntimeAliveBeat is the outcome of recording one heartbeat.
type RuntimeAliveBeat struct {
	// Added is true when the runtime was not in the set before this beat:
	// it just came online (or Redis lost it) and the caller owns the online
	// edge write.
	Added bool
	// At is the Redis time of the beat.
	At  time.Time
	Err error
}

// RuntimeAliveEntry is one member with the time of its latest beat.
type RuntimeAliveEntry struct {
	RuntimeID string
	At        time.Time
}

// Beat records a heartbeat for runtimeID.
func (s *RuntimeAliveSet) Beat(ctx context.Context, runtimeID string) RuntimeAliveBeat {
	if !s.Available() {
		return RuntimeAliveBeat{Err: errors.New("runtime alive set: unavailable")}
	}
	return parseRuntimeAliveBeat(runtimeAliveBeatScript.Run(ctx, s.rdb, []string{runtimeAliveSetKey}, runtimeID))
}

// queueBeat adds a beat to a shared heartbeat pipeline. EVAL (not EVALSHA) is
// used because a pipeline cannot fall back on NOSCRIPT mid-flight; the script
// body is small.
func (s *RuntimeAliveSet) queueBeat(ctx context.Context, pipe redis.Pipeliner, runtimeID string) *redis.Cmd {
	return runtimeAliveBeatScript.Eval(ctx, pipe, []string{runtimeAliveSetKey}, runtimeID)
}

func parseRuntimeAliveBeat(cmd *redis.Cmd) RuntimeAliveBeat {
	vals, err := cmd.Int64Slice()
	if err != nil {
		return RuntimeAliveBeat{Err: fmt.Errorf("runtime alive beat: %w", err)}
	}
	if len(vals) != 2 {
		return RuntimeAliveBeat{Err: fmt.Errorf("runtime alive beat: unexpected reply length %d", len(vals))}
	}
	return RuntimeAliveBeat{Added: vals[0] == 1, At: time.UnixMicro(vals[1])}
}

// Remove drops runtimes from the set. The caller has made the database say
// they are not online (or wants the next heartbeat to redo the online edge).
func (s *RuntimeAliveSet) Remove(ctx context.Context, runtimeIDs ...string) error {
	if !s.Available() || len(runtimeIDs) == 0 {
		return nil
	}
	return forEachRuntimeAlivePage(runtimeIDs, func(page []string) error {
		members := make([]any, len(page))
		for i, id := range page {
			members[i] = id
		}
		if err := s.rdb.ZRem(ctx, runtimeAliveSetKey, members...).Err(); err != nil {
			return fmt.Errorf("runtime alive remove: %w", err)
		}
		return nil
	})
}

// Restore puts swept entries back with their original scores, unless a newer
// beat already re-added them. Used when the database offline write failed so
// the next sweep retries it.
func (s *RuntimeAliveSet) Restore(ctx context.Context, entries []RuntimeAliveEntry) error {
	if !s.Available() || len(entries) == 0 {
		return nil
	}
	members := make([]redis.Z, len(entries))
	for i, e := range entries {
		members[i] = redis.Z{Score: float64(e.At.UnixMicro()), Member: e.RuntimeID}
	}
	if err := s.rdb.ZAddNX(ctx, runtimeAliveSetKey, members...).Err(); err != nil {
		return fmt.Errorf("runtime alive restore: %w", err)
	}
	return nil
}

// Seed adds runtimes that are missing from the set with the current Redis
// time. Existing members keep their score. Returns how many were added.
func (s *RuntimeAliveSet) Seed(ctx context.Context, runtimeIDs []string) (int, error) {
	if !s.Available() || len(runtimeIDs) == 0 {
		return 0, nil
	}
	total := 0
	err := forEachRuntimeAlivePage(runtimeIDs, func(page []string) error {
		args := make([]any, len(page))
		for i, id := range page {
			args[i] = id
		}
		added, err := runtimeAliveSeedScript.Run(ctx, s.rdb, []string{runtimeAliveSetKey}, args...).Int()
		if err != nil {
			return fmt.Errorf("runtime alive seed: %w", err)
		}
		total += added
		return nil
	})
	return total, err
}

// RuntimeAliveSweepOptions tunes one sweep.
type RuntimeAliveSweepOptions struct {
	TTL           time.Duration
	Limit         int
	BreakerWindow time.Duration
	BreakerRatio  float64
	BreakerMin    int
}

// RuntimeAliveSweep is the outcome of one sweep.
type RuntimeAliveSweep struct {
	// Victims were removed from the set; the caller owns their offline edge.
	Victims []RuntimeAliveEntry
	// BreakerTripped means recently-stale members were kept (see the script).
	BreakerTripped bool
	Stale, Total   int64
}

// Sweep removes members that stopped beating and returns them.
func (s *RuntimeAliveSet) Sweep(ctx context.Context, opts RuntimeAliveSweepOptions) (RuntimeAliveSweep, error) {
	if !s.Available() {
		return RuntimeAliveSweep{}, errors.New("runtime alive set: unavailable")
	}
	raw, err := runtimeAliveSweepScript.Run(ctx, s.rdb, []string{runtimeAliveSetKey},
		opts.TTL.Microseconds(),
		opts.Limit,
		opts.BreakerWindow.Microseconds(),
		strconv.FormatFloat(opts.BreakerRatio, 'f', -1, 64),
		opts.BreakerMin,
	).Slice()
	if err != nil {
		return RuntimeAliveSweep{}, fmt.Errorf("runtime alive sweep: %w", err)
	}
	if len(raw) < 4 || (len(raw)-4)%2 != 0 {
		return RuntimeAliveSweep{}, fmt.Errorf("runtime alive sweep: unexpected reply length %d", len(raw))
	}
	out := RuntimeAliveSweep{
		BreakerTripped: toInt64(raw[0]) == 1,
		Stale:          toInt64(raw[1]),
		Total:          toInt64(raw[2]),
	}
	for i := 4; i < len(raw); i += 2 {
		id, _ := raw[i].(string)
		score, err := strconv.ParseFloat(fmt.Sprint(raw[i+1]), 64)
		if id == "" || err != nil {
			return RuntimeAliveSweep{}, fmt.Errorf("runtime alive sweep: bad member %v/%v", raw[i], raw[i+1])
		}
		out.Victims = append(out.Victims, RuntimeAliveEntry{RuntimeID: id, At: time.UnixMicro(int64(score))})
	}
	return out, nil
}

func toInt64(v any) int64 {
	n, _ := v.(int64)
	return n
}

// Scores returns the latest beat time of each runtime that is in the set.
// Runtimes not in the set are absent from the map.
func (s *RuntimeAliveSet) Scores(ctx context.Context, runtimeIDs []string) (map[string]time.Time, error) {
	out := make(map[string]time.Time, len(runtimeIDs))
	if !s.Available() || len(runtimeIDs) == 0 {
		return out, nil
	}
	err := forEachRuntimeAlivePage(runtimeIDs, func(page []string) error {
		pipe := s.rdb.Pipeline()
		cmds := make([]*redis.FloatCmd, len(page))
		for i, id := range page {
			cmds[i] = pipe.ZScore(ctx, runtimeAliveSetKey, id)
		}
		if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
			return fmt.Errorf("runtime alive scores: %w", err)
		}
		for i, cmd := range cmds {
			score, err := cmd.Result()
			if errors.Is(err, redis.Nil) {
				continue
			}
			if err != nil {
				return fmt.Errorf("runtime alive scores: %w", err)
			}
			out[page[i]] = time.UnixMicro(int64(score))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// AliveBatch reports which runtimes beat within ttl by the Redis clock.
func (s *RuntimeAliveSet) AliveBatch(ctx context.Context, runtimeIDs []string, ttl time.Duration) (map[string]bool, error) {
	out := make(map[string]bool, len(runtimeIDs))
	if !s.Available() || len(runtimeIDs) == 0 {
		return out, nil
	}
	err := forEachRuntimeAlivePage(runtimeIDs, func(page []string) error {
		args := make([]any, 0, len(page)+1)
		args = append(args, ttl.Microseconds())
		for _, id := range page {
			args = append(args, id)
		}
		vals, err := runtimeAliveCheckScript.Run(ctx, s.rdb, []string{runtimeAliveSetKey}, args...).Int64Slice()
		if err != nil {
			return fmt.Errorf("runtime alive check: %w", err)
		}
		if len(vals) != len(page) {
			return fmt.Errorf("runtime alive check: unexpected reply length %d", len(vals))
		}
		for i, id := range page {
			out[id] = vals[i] == 1
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Stale lists up to limit members whose latest beat is older than olderThan,
// without removing them.
func (s *RuntimeAliveSet) Stale(ctx context.Context, olderThan time.Duration, limit int) ([]string, error) {
	if !s.Available() {
		return nil, nil
	}
	ids, err := runtimeAliveStaleScript.Run(ctx, s.rdb, []string{runtimeAliveSetKey}, olderThan.Microseconds(), limit).StringSlice()
	if err != nil {
		return nil, fmt.Errorf("runtime alive stale: %w", err)
	}
	return ids, nil
}

// Page returns members by rank in [start, stop].
func (s *RuntimeAliveSet) Page(ctx context.Context, start, stop int64) ([]string, error) {
	if !s.Available() {
		return nil, nil
	}
	ids, err := s.rdb.ZRange(ctx, runtimeAliveSetKey, start, stop).Result()
	if err != nil {
		return nil, fmt.Errorf("runtime alive page: %w", err)
	}
	return ids, nil
}

// TryReconcileLock takes the cluster-wide reconciliation lock for ttl. It is
// never released explicitly: the TTL is shorter than the reconcile interval.
func (s *RuntimeAliveSet) TryReconcileLock(ctx context.Context, ttl time.Duration) (bool, error) {
	if !s.Available() {
		return false, nil
	}
	ok, err := s.rdb.SetNX(ctx, runtimeAliveReconcileLock, "1", ttl).Result()
	if err != nil {
		return false, fmt.Errorf("runtime alive reconcile lock: %w", err)
	}
	return ok, nil
}
