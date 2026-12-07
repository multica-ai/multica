package auth

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// AuthCacheTTL bounds how long a token-hash lookup stays cached before
// the auth middleware goes back to Postgres. Shared by PATCache and
// DaemonTokenCache so both kinds of token follow the same revocation
// latency contract. Short enough that revocation lag from a missed
// invalidation is bounded; long enough that a high-frequency client
// (CLI, daemon) collapses from one DB round-trip per request to one
// per TTL window.
const AuthCacheTTL = 10 * time.Minute

// patCachePrefix namespaces auth-cache keys away from the realtime relay
// (ws:*) and local-skill (mul:local_skill:*) keys.
//
// v2 entries can hold a revoked marker. The v1 reader returns any present
// value as the token's user id, so v2 must never write under v1 keys;
// Invalidate still deletes the v1 key that pre-upgrade servers may have
// filled.
const (
	patCachePrefix       = "mul:auth:pat:v2:"
	legacyPATCachePrefix = "mul:auth:pat:"
)

// PATCache caches resolved PAT lookups in Redis. A nil *PATCache is safe
// to use — every method becomes a no-op or reports a cache miss, and the
// auth middleware degrades to direct DB lookups.
//
// Invalidate overwrites the entry with a revoked marker for a full
// AuthCacheTTL and Set only fills an absent key (SETNX), so a lookup that
// read the token before its revocation committed cannot re-cache it.
type localPATEntry struct {
	userID    string
	expiresAt int64
}

type PATCache struct {
	rdb     redis.UniversalClient
	mu      sync.RWMutex
	local   map[string]localPATEntry
	isLocal bool
}

// patRevokedValue can never be a user id.
const patRevokedValue = "revoked"

// NewPATCache returns a cache backed by rdb. Pass nil to disable caching;
// the returned *PATCache is safe to call but never hits Redis.
func NewPATCache(rdb redis.UniversalClient) *PATCache {
	if rdb == nil {
		return nil
	}
	return &PATCache{rdb: rdb}
}

// NewLocalPATCache returns an in-process L1 PAT cache for single-node
// deployments without Redis so high-frequency daemon/CLI requests do not hit
// Postgres and write last_used_at WAL on every request.
func NewLocalPATCache() *PATCache {
	return &PATCache{
		local:   make(map[string]localPATEntry, 256),
		isLocal: true,
	}
}

func patCacheKey(hash string) string { return patCachePrefix + hash }

func legacyPATCacheKey(hash string) string { return legacyPATCachePrefix + hash }

// Get returns the cached user_id for a token hash. ok=false on cache miss
// or any Redis error — a dead Redis must not take down auth.
func (c *PATCache) Get(ctx context.Context, hash string) (userID string, ok bool) {
	if c == nil {
		return "", false
	}
	if c.isLocal {
		now := time.Now().UnixNano()
		c.mu.RLock()
		e, exists := c.local[hash]
		c.mu.RUnlock()
		if !exists || now >= e.expiresAt || e.userID == patRevokedValue {
			return "", false
		}
		return e.userID, true
	}
	v, err := c.rdb.Get(ctx, patCacheKey(hash)).Result()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			slog.Warn("pat_cache: get failed; falling back to DB", "error", err)
		}
		return "", false
	}
	if v == patRevokedValue {
		return "", false
	}
	return v, true
}

// Set populates an absent entry with the given TTL. Callers MUST pass a TTL no
// longer than the token's remaining lifetime — otherwise an entry could
// outlive the PAT's expires_at and let an expired token pass auth on
// cache hit. Use TTLForExpiry to compute it from a token's expires_at.
//
// Errors are logged and swallowed — a cache write failure is not a
// request failure.
func (c *PATCache) Set(ctx context.Context, hash, userID string, ttl time.Duration) {
	if c == nil || ttl <= 0 {
		return
	}
	if c.isLocal {
		now := time.Now().UnixNano()
		c.mu.Lock()
		if existing, ok := c.local[hash]; !ok || now >= existing.expiresAt {
			c.local[hash] = localPATEntry{userID: userID, expiresAt: now + ttl.Nanoseconds()}
		}
		c.mu.Unlock()
		return
	}
	if err := c.rdb.SetNX(ctx, patCacheKey(hash), userID, ttl).Err(); err != nil {
		slog.Warn("pat_cache: set failed", "error", err)
	}
}

// TTLForExpiry returns the cache TTL for a token given its expires_at.
//   - Zero expiresAt (token never expires) → full AuthCacheTTL.
//   - expiresAt in the future → min(AuthCacheTTL, time until expiry).
//   - expiresAt at or before now → 0 (caller should skip caching; the
//     middleware shouldn't reach here because the SELECT already
//     filters expired tokens, but a TOCTOU between SELECT and Set is
//     possible).
//
// Pass time.Time{} when the token has no expiry (pgtype.Timestamptz with
// Valid=false maps to a zero Time).
func TTLForExpiry(now, expiresAt time.Time) time.Duration {
	if expiresAt.IsZero() {
		return AuthCacheTTL
	}
	remaining := expiresAt.Sub(now)
	if remaining <= 0 {
		return 0
	}
	if remaining < AuthCacheTTL {
		return remaining
	}
	return AuthCacheTTL
}

// Invalidate marks hash revoked. Called after PAT revocation commits so the
// revoke takes effect immediately rather than waiting for the TTL.
func (c *PATCache) Invalidate(ctx context.Context, hash string) {
	if c == nil {
		return
	}
	if c.isLocal {
		c.mu.Lock()
		c.local[hash] = localPATEntry{
			userID:    patRevokedValue,
			expiresAt: time.Now().Add(AuthCacheTTL).UnixNano(),
		}
		c.mu.Unlock()
		return
	}
	key := patCacheKey(hash)
	stale := []string{legacyPATCacheKey(hash)}
	if err := c.rdb.Set(ctx, key, patRevokedValue, AuthCacheTTL).Err(); err != nil {
		slog.Warn("pat_cache: invalidate failed; deleting", "error", err)
		stale = append(stale, key)
	}
	// One key per DEL: the keys can hash to different cluster slots.
	for _, k := range stale {
		if err := c.rdb.Del(ctx, k).Err(); err != nil {
			slog.Warn("pat_cache: delete failed; entry will expire on TTL", "error", err)
		}
	}
}
