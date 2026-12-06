package auth

import (
	"context"
	"errors"
	"log/slog"
	"strings"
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
type PATCache struct {
	rdb redis.UniversalClient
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

func patCacheKey(hash string) string { return patCachePrefix + hash }

func legacyPATCacheKey(hash string) string { return legacyPATCachePrefix + hash }

// patCacheServiceSuffix is appended to the cached user_id when the PAT's
// owner is a service account (user.kind='service'). Human-owned entries stay
// in the legacy bare-user_id format so entries written before this field
// existed still parse (as non-service) across a rolling deploy.
const patCacheServiceSuffix = "service"

// PATAuth is the cached decision for a PAT hash: the user the token belongs
// to and whether that user is a service (machine) account. Service accounts
// use ordinary mul_ PATs, but their requests are classified differently by
// the actor guards, so the kind must survive a cache hit — not just a cache
// miss.
type PATAuth struct {
	UserID    string
	IsService bool
}

func parsePATCacheValue(v string) PATAuth {
	if i := strings.IndexByte(v, '|'); i >= 0 {
		return PATAuth{UserID: v[:i], IsService: v[i+1:] == patCacheServiceSuffix}
	}
	return PATAuth{UserID: v}
}

func formatPATCacheValue(p PATAuth) string {
	if p.IsService {
		return p.UserID + "|" + patCacheServiceSuffix
	}
	return p.UserID
}

// Get returns the cached auth decision for a token hash. ok=false on cache
// miss or any Redis error — a dead Redis must not take down auth.
func (c *PATCache) Get(ctx context.Context, hash string) (PATAuth, bool) {
	if c == nil {
		return PATAuth{}, false
	}
	v, err := c.rdb.Get(ctx, patCacheKey(hash)).Result()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			slog.Warn("pat_cache: get failed; falling back to DB", "error", err)
		}
		return PATAuth{}, false
	}
	if v == patRevokedValue {
		return PATAuth{}, false
	}
	return parsePATCacheValue(v), true
}

// Set populates an absent entry with the given TTL. Callers MUST pass a TTL no
// longer than the token's remaining lifetime — otherwise an entry could
// outlive the PAT's expires_at and let an expired token pass auth on
// cache hit. Use TTLForExpiry to compute it from a token's expires_at.
//
// Errors are logged and swallowed — a cache write failure is not a
// request failure.
func (c *PATCache) Set(ctx context.Context, hash string, auth PATAuth, ttl time.Duration) {
	if c == nil || ttl <= 0 {
		return
	}
	if err := c.rdb.SetNX(ctx, patCacheKey(hash), formatPATCacheValue(auth), ttl).Err(); err != nil {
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
