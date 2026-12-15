package handler

import (
	"context"
	"fmt"
	"time"

	"github.com/multica-ai/multica/server/internal/redisresilience"
	"github.com/redis/go-redis/v9"
)

// A heartbeat writes the runtime's liveness key and probes four pending-work
// queues (update, model list, local skill list, local skill import). Issued one
// store at a time that is five Redis round trips per beat; when every one of
// those stores is backed by the same Redis client, the heartbeat instead queues
// all five commands on one client-side pipeline and pays a single round trip.
//
// It is a plain pipeline rather than MULTI/EXEC or a Lua script on purpose: the
// liveness key and the {runtime_pending} queue keys live in different Redis
// Cluster slots, and a cluster client splits a plain pipeline per node, so this
// works unchanged with REDIS_CLUSTER_MODE=true. None of the five commands needs
// to be atomic with the others.

// heartbeatPipelinedTouch is implemented by a Redis-backed LivenessStore so the
// heartbeat can fold its liveness write into the shared pipeline.
type heartbeatPipelinedTouch interface {
	heartbeatRedisClient() redis.UniversalClient
	queueTouch(ctx context.Context, pipe redis.Pipeliner, runtimeID string, ttl time.Duration) *redis.StatusCmd
}

// heartbeatPipelinedProbe is implemented by a Redis-backed pending-work store
// so the heartbeat can fold its HasPending probe into the shared pipeline.
// queueHasPending must read exactly what the store's HasPending reads.
type heartbeatPipelinedProbe interface {
	heartbeatRedisClient() redis.UniversalClient
	queueHasPending(ctx context.Context, pipe redis.Pipeliner, runtimeID string) *redis.IntCmd
}

// heartbeatProbe is one HasPending answer: whether the queue had work, or why
// the probe failed.
type heartbeatProbe struct {
	Has bool
	Err error
}

// heartbeatRedisRound is the outcome of the heartbeat's single pipelined Redis
// round trip. recordHeartbeatState consumes TouchErr in place of calling
// LivenessStore.Touch, and processHeartbeat consumes the probes in place of
// calling each store's HasPending.
type heartbeatRedisRound struct {
	TouchErr         error
	Update           heartbeatProbe
	ModelList        heartbeatProbe
	LocalSkillList   heartbeatProbe
	LocalSkillImport heartbeatProbe
}

// heartbeatRedisPipeline returns the Redis client shared by the liveness store
// and all four pending-work stores, or nil when any of them is not Redis-backed
// or they do not share one client. A nil result keeps the per-store calls, which
// is how self-hosted deployments without Redis (in-memory stores) keep their
// existing behavior.
func (h *Handler) heartbeatRedisPipeline() redis.UniversalClient {
	if h.LivenessStore == nil || !h.LivenessStore.Available() {
		return nil
	}
	touch, ok := h.LivenessStore.(heartbeatPipelinedTouch)
	if !ok {
		return nil
	}
	rdb := touch.heartbeatRedisClient()
	if rdb == nil {
		return nil
	}
	for _, store := range []any{h.UpdateStore, h.ModelListStore, h.LocalSkillListStore, h.LocalSkillImportStore} {
		probe, ok := store.(heartbeatPipelinedProbe)
		if !ok || probe.heartbeatRedisClient() != rdb {
			return nil
		}
	}
	return rdb
}

// runHeartbeatRedisRound sends the liveness write and the four HasPending
// probes as one pipeline. It returns nil when the stores cannot share a
// pipeline (see heartbeatRedisPipeline); callers then use the per-store calls.
//
// livenessID is the runtime ID the liveness key is written under — the one
// recordHeartbeatState would Touch — and pendingID the one processHeartbeat
// probes with. They only differ when an HTTP heartbeat names its runtime with
// a non-canonical UUID spelling.
//
// The pipeline runs under the caller's ctx, exactly as the standalone Touch
// did, so a slow Redis is no more likely to push the liveness write onto the
// DB fallback than before. The probes no longer need their own short timeout:
// they ride the round trip the Touch was already paying for.
func (h *Handler) runHeartbeatRedisRound(ctx context.Context, livenessID, pendingID string) *heartbeatRedisRound {
	rdb := h.heartbeatRedisPipeline()
	if rdb == nil {
		return nil
	}
	var (
		breaker *redisresilience.CircuitBreaker
		isProbe bool
		opCtx   = ctx
		cancel  context.CancelFunc
	)
	if liveness, ok := h.LivenessStore.(*RedisLivenessStore); ok {
		breaker = liveness.breaker
		allowed, probe := redisresilience.AllowDegradable(ctx, breaker)
		if !allowed {
			return circuitOpenHeartbeatRound()
		}
		isProbe = probe
		opCtx, cancel = redisresilience.WithTimeout(ctx, redisresilience.DefaultBatchCacheTimeout)
		defer cancel()
	}

	pipe := rdb.Pipeline()
	queued := h.queueHeartbeatRedisRound(opCtx, pipe, livenessID, pendingID)
	// Exec reports only the first failure; every command carries its own
	// error, which is what each consumer acts on below.
	_, execErr := pipe.Exec(opCtx)
	if breaker != nil {
		redisresilience.Observe(ctx, breaker, isProbe, execErr)
	}
	return queued.result()
}

// runHeartbeatRedisRounds is runHeartbeatRedisRound for an HTTP heartbeat
// batch (MUL-11328): every runtime's liveness write and probes go out on one
// pipeline, so a batch of N runtimes still costs a single Redis round trip.
// The result is aligned with runtimeIDs, which are canonical, so each serves
// as both the liveness and the pending ID. It returns nil when the stores
// cannot share a pipeline.
func (h *Handler) runHeartbeatRedisRounds(ctx context.Context, runtimeIDs []string) []*heartbeatRedisRound {
	rdb := h.heartbeatRedisPipeline()
	if rdb == nil || len(runtimeIDs) == 0 {
		return nil
	}
	var (
		breaker *redisresilience.CircuitBreaker
		isProbe bool
		opCtx   = ctx
		cancel  context.CancelFunc
	)
	if liveness, ok := h.LivenessStore.(*RedisLivenessStore); ok {
		breaker = liveness.breaker
		allowed, probe := redisresilience.AllowDegradable(ctx, breaker)
		if !allowed {
			rounds := make([]*heartbeatRedisRound, len(runtimeIDs))
			for i := range rounds {
				rounds[i] = circuitOpenHeartbeatRound()
			}
			return rounds
		}
		isProbe = probe
		opCtx, cancel = redisresilience.WithTimeout(ctx, redisresilience.DefaultBatchCacheTimeout)
		defer cancel()
	}
	pipe := rdb.Pipeline()
	queued := make([]queuedHeartbeatRedisRound, len(runtimeIDs))
	for i, runtimeID := range runtimeIDs {
		queued[i] = h.queueHeartbeatRedisRound(opCtx, pipe, runtimeID, runtimeID)
	}
	_, execErr := pipe.Exec(opCtx)
	if breaker != nil {
		redisresilience.Observe(ctx, breaker, isProbe, execErr)
	}
	rounds := make([]*heartbeatRedisRound, len(queued))
	for i := range queued {
		rounds[i] = queued[i].result()
	}
	return rounds
}

func circuitOpenHeartbeatRound() *heartbeatRedisRound {
	err := redisresilience.ErrCircuitOpen
	return &heartbeatRedisRound{
		TouchErr:         fmt.Errorf("liveness touch: %w", err),
		Update:           heartbeatProbe{Err: fmt.Errorf("zcard pending: %w", err)},
		ModelList:        heartbeatProbe{Err: fmt.Errorf("zcard pending: %w", err)},
		LocalSkillList:   heartbeatProbe{Err: fmt.Errorf("zcard pending: %w", err)},
		LocalSkillImport: heartbeatProbe{Err: fmt.Errorf("zcard pending: %w", err)},
	}
}

// queuedHeartbeatRedisRound holds one runtime's commands on a shared pipeline
// until it has been executed.
type queuedHeartbeatRedisRound struct {
	touch            *redis.StatusCmd
	update           *redis.IntCmd
	modelList        *redis.IntCmd
	localSkillList   *redis.IntCmd
	localSkillImport *redis.IntCmd
}

// queueHeartbeatRedisRound queues one runtime's liveness write and four
// probes. The caller must have checked heartbeatRedisPipeline.
func (h *Handler) queueHeartbeatRedisRound(ctx context.Context, pipe redis.Pipeliner, livenessID, pendingID string) queuedHeartbeatRedisRound {
	return queuedHeartbeatRedisRound{
		touch:            h.LivenessStore.(heartbeatPipelinedTouch).queueTouch(ctx, pipe, livenessID, runtimeLivenessTTL),
		update:           h.UpdateStore.(heartbeatPipelinedProbe).queueHasPending(ctx, pipe, pendingID),
		modelList:        h.ModelListStore.(heartbeatPipelinedProbe).queueHasPending(ctx, pipe, pendingID),
		localSkillList:   h.LocalSkillListStore.(heartbeatPipelinedProbe).queueHasPending(ctx, pipe, pendingID),
		localSkillImport: h.LocalSkillImportStore.(heartbeatPipelinedProbe).queueHasPending(ctx, pipe, pendingID),
	}
}

// result reads the executed commands.
func (q queuedHeartbeatRedisRound) result() *heartbeatRedisRound {
	round := &heartbeatRedisRound{
		Update:           pendingProbeResult(q.update),
		ModelList:        pendingProbeResult(q.modelList),
		LocalSkillList:   pendingProbeResult(q.localSkillList),
		LocalSkillImport: pendingProbeResult(q.localSkillImport),
	}
	if err := q.touch.Err(); err != nil {
		round.TouchErr = fmt.Errorf("liveness touch: %w", err)
	}
	return round
}

func pendingProbeResult(cmd *redis.IntCmd) heartbeatProbe {
	count, err := cmd.Result()
	if err != nil {
		return heartbeatProbe{Err: fmt.Errorf("zcard pending: %w", err)}
	}
	return heartbeatProbe{Has: count > 0}
}

// probeHeartbeatQueue answers one HasPending question for processHeartbeat:
// from the pipelined round when there was one, otherwise by calling the
// store with the per-probe timeout.
func probeHeartbeatQueue(ctx context.Context, runtimeID string, pipelined *heartbeatProbe, hasPending func(context.Context, string) (bool, error)) (bool, error) {
	if pipelined != nil {
		return pipelined.Has, pipelined.Err
	}
	probeCtx, cancel := context.WithTimeout(ctx, heartbeatHasPendingTimeout)
	defer cancel()
	return hasPending(probeCtx, runtimeID)
}

// Pipeline hooks for the Redis-backed stores. Each reads or writes the same
// key with the same command as the store's own Touch / HasPending.

func (s *RedisLivenessStore) heartbeatRedisClient() redis.UniversalClient { return s.rdb }

func (s *RedisLivenessStore) queueTouch(ctx context.Context, pipe redis.Pipeliner, runtimeID string, ttl time.Duration) *redis.StatusCmd {
	return pipe.Set(ctx, runtimeLivenessKey(runtimeID), "1", ttl)
}

func (s *RedisUpdateStore) heartbeatRedisClient() redis.UniversalClient {
	if s.heartbeatProbeRDB != nil {
		return s.heartbeatProbeRDB
	}
	return s.rdb
}

func (s *RedisUpdateStore) queueHasPending(ctx context.Context, pipe redis.Pipeliner, runtimeID string) *redis.IntCmd {
	return pipe.ZCard(ctx, updatePendingKey(runtimeID))
}

func (s *RedisModelListStore) heartbeatRedisClient() redis.UniversalClient {
	if s.heartbeatProbeRDB != nil {
		return s.heartbeatProbeRDB
	}
	return s.rdb
}

func (s *RedisModelListStore) queueHasPending(ctx context.Context, pipe redis.Pipeliner, runtimeID string) *redis.IntCmd {
	return pipe.ZCard(ctx, modelListPendingKey(runtimeID))
}

func (s *RedisLocalSkillListStore) heartbeatRedisClient() redis.UniversalClient {
	if s.heartbeatProbeRDB != nil {
		return s.heartbeatProbeRDB
	}
	return s.rdb
}

func (s *RedisLocalSkillListStore) queueHasPending(ctx context.Context, pipe redis.Pipeliner, runtimeID string) *redis.IntCmd {
	return pipe.ZCard(ctx, localSkillListPendingKey(runtimeID))
}

func (s *RedisLocalSkillImportStore) heartbeatRedisClient() redis.UniversalClient {
	if s.heartbeatProbeRDB != nil {
		return s.heartbeatProbeRDB
	}
	return s.rdb
}

func (s *RedisLocalSkillImportStore) queueHasPending(ctx context.Context, pipe redis.Pipeliner, runtimeID string) *redis.IntCmd {
	return pipe.ZCard(ctx, localSkillImportPendingKey(runtimeID))
}
