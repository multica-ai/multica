package main

import (
	"time"

	"github.com/redis/go-redis/v9"
)

// Dedicated Redis clients for hot-path caches and realtime relay writes.
// Kept separate from storeRedis so rate limiters, distributed locks, and
// fail-closed auth/invitation guards preserve their exact timeout and retry
// semantics.
const (
	defaultCacheRedisMaxPoolSize = 16
	cacheRedisDialTimeout        = 200 * time.Millisecond
	// ReadTimeout/WriteTimeout sit at 300ms while ContextTimeoutEnabled=true.
	// go-redis conn.deadline() picks min(ctx.Deadline(), now+ReadTimeout):
	// single-key cache ops pass a 100ms ctx (enforced at 100ms), whereas
	// batched Pipeline GETs (such as RedisLivenessStore.IsAliveBatch and
	// EmptyClaimCache.Probe) pass a 250ms ctx so they are not clipped to 100ms.
	cacheRedisReadTimeout  = 300 * time.Millisecond
	cacheRedisWriteTimeout = 300 * time.Millisecond
	cacheRedisPoolTimeout  = 150 * time.Millisecond
)

// newCacheRedisClient derives a short-timeout, zero-retry Redis client with a
// conservatively bounded connection pool for hot-path degradable caches and
// runtime liveness checks. It never mutates base.
func newCacheRedisClient(base *redis.UniversalOptions, suffix string) (redis.UniversalClient, int) {
	opts := *base
	opts.ContextTimeoutEnabled = true
	opts.MaxRetries = -1
	opts.DialTimeout = cacheRedisDialTimeout
	opts.ReadTimeout = cacheRedisReadTimeout
	opts.WriteTimeout = cacheRedisWriteTimeout
	opts.PoolTimeout = cacheRedisPoolTimeout
	opts.MinIdleConns = 0

	poolSize := defaultCacheRedisMaxPoolSize
	if opts.PoolSize > 0 && opts.PoolSize < poolSize {
		poolSize = opts.PoolSize
	}
	poolSize = envPositiveInt("REDIS_CACHE_POOL_SIZE", poolSize)
	opts.PoolSize = poolSize

	return newNamedRedisClient(&opts, suffix), poolSize
}

// newRelayWriteRedisClient derives the realtime relay write client with
// ContextTimeoutEnabled=true and MaxRetries=-1 while preserving base socket
// timeouts (>= 2s by default in go-redis). This lets PublishWithID enforce a
// 200ms per-XADD deadline without clipping maintainStreams or heartbeatOnce's
// 2s maintenance contexts. It never mutates base.
func newRelayWriteRedisClient(base *redis.UniversalOptions, suffix string) redis.UniversalClient {
	opts := *base
	opts.ContextTimeoutEnabled = true
	opts.MaxRetries = -1
	return newNamedRedisClient(&opts, suffix)
}
