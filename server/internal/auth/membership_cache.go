package auth

import (
	"context"
	"errors"
	"time"

	"github.com/multica-ai/multica/server/internal/redisresilience"
	"github.com/redis/go-redis/v9"
)

// v2 entries carry a revoked marker. The v1 reader treats any present key as
// a member, so v2 must never write under v1 keys; Invalidate still deletes
// the v1 key that pre-upgrade servers may have filled.
const (
	membershipCachePrefix       = "mul:auth:member:v2:"
	legacyMembershipCachePrefix = "mul:auth:member:"
)

// MembershipCacheTTL bounds how long a workspace membership lookup stays
// cached before the handler goes back to Postgres. Short enough that a
// removed member loses access within minutes; long enough that a
// high-frequency caller (daemon heartbeat every ~15s) collapses from one
// DB round-trip per request to one per TTL window.
const MembershipCacheTTL = 5 * time.Minute

// MembershipCache caches workspace membership existence checks in Redis.
// It tracks ONLY whether a user is a member of a workspace — it does NOT
// store role information. Authorization decisions that depend on role
// (requireWorkspaceRole, RequireWorkspaceRoleFromURL) MUST always query
// the database directly.
//
// Revocation: Invalidate overwrites the entry with a revoked marker for a
// full TTL, and Set only fills an absent key (SETNX). A request that read the
// member row before the removal committed therefore cannot write its stale
// answer back: either its fill lands first and the marker replaces it, or it
// finds the key taken. Only a failed Invalidate leaves an entry to expire on
// its TTL.
//
// A nil *MembershipCache is safe to use — every method becomes a no-op or
// reports a cache miss, and the caller degrades to direct DB lookups.
type MembershipCache struct {
	rdb     redis.UniversalClient
	breaker *redisresilience.CircuitBreaker
}

const (
	membershipCachedValue  = "1"
	membershipRevokedValue = "0"
)

// NewMembershipCache returns a cache backed by rdb. Pass nil to disable
// caching; the returned *MembershipCache is safe to call but never hits
// Redis.
func NewMembershipCache(rdb redis.UniversalClient) *MembershipCache {
	if rdb == nil {
		return nil
	}
	return &MembershipCache{rdb: rdb, breaker: redisresilience.DefaultCacheBreaker()}
}

func membershipKey(userID, workspaceID string) string {
	return membershipCachePrefix + userID + ":" + workspaceID
}

func legacyMembershipKey(userID, workspaceID string) string {
	return legacyMembershipCachePrefix + userID + ":" + workspaceID
}

// Get returns whether the user is a cached member of the workspace.
// Returns false on miss or any Redis error.
func (c *MembershipCache) Get(ctx context.Context, userID, workspaceID string) (ok bool) {
	ok, err := c.Lookup(ctx, userID, workspaceID)
	if err != nil && !errors.Is(err, redisresilience.ErrCircuitOpen) {
		redisresilience.DefaultLogLimiter().Warn("membership_cache:get", "membership_cache: get failed; falling back to DB", "error", err)
	}
	return ok
}

// Lookup is Get for a caller that must tell a miss from a failing Redis: err
// is nil on a hit or a miss, and set only when Redis could not answer.
func (c *MembershipCache) Lookup(ctx context.Context, userID, workspaceID string) (bool, error) {
	if c == nil {
		return false, nil
	}
	allowed, isProbe := redisresilience.AllowDegradable(ctx, c.breaker)
	if !allowed {
		return false, redisresilience.ErrCircuitOpen
	}
	rctx, cancel := redisresilience.WithTimeout(ctx, redisresilience.DefaultCacheTimeout)
	v, err := c.rdb.Get(rctx, membershipKey(userID, workspaceID)).Result()
	cancel()
	redisresilience.Observe(ctx, c.breaker, isProbe, err)
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return v == membershipCachedValue, nil
}

// Set caches the existence of membership for the given user+workspace pair,
// unless the key is already taken — by a fresher fill or by a revocation.
func (c *MembershipCache) Set(ctx context.Context, userID, workspaceID string) {
	if c == nil {
		return
	}
	allowed, isProbe := redisresilience.AllowDegradable(ctx, c.breaker)
	if !allowed {
		return
	}
	rctx, cancel := redisresilience.WithTimeout(ctx, redisresilience.DefaultCacheTimeout)
	err := c.rdb.SetNX(rctx, membershipKey(userID, workspaceID), membershipCachedValue, MembershipCacheTTL).Err()
	cancel()
	redisresilience.Observe(ctx, c.breaker, isProbe, err)
	if err != nil {
		redisresilience.DefaultLogLimiter().Warn("membership_cache:set", "membership_cache: set failed", "error", err)
	}
}

// Invalidate marks the user+workspace pair revoked so no in-flight lookup can
// re-cache it. Call it after the membership change commits.
func (c *MembershipCache) Invalidate(ctx context.Context, userID, workspaceID string) {
	if c == nil {
		return
	}
	key := membershipKey(userID, workspaceID)
	stale := []string{legacyMembershipKey(userID, workspaceID)}
	rctx, cancel := redisresilience.WithTimeout(ctx, redisresilience.DefaultCacheTimeout)
	err := c.rdb.Set(rctx, key, membershipRevokedValue, MembershipCacheTTL).Err()
	cancel()
	redisresilience.Observe(ctx, c.breaker, false, err)
	if err != nil {
		redisresilience.DefaultLogLimiter().Warn("membership_cache:invalidate", "membership_cache: invalidate failed; deleting", "error", err)
		stale = append(stale, key)
	}
	// One key per DEL: the keys can hash to different cluster slots.
	for _, k := range stale {
		dctx, dcancel := redisresilience.WithTimeout(ctx, redisresilience.DefaultCacheTimeout)
		derr := c.rdb.Del(dctx, k).Err()
		dcancel()
		redisresilience.Observe(ctx, c.breaker, false, derr)
		if derr != nil {
			redisresilience.DefaultLogLimiter().Warn("membership_cache:delete", "membership_cache: delete failed; entry will expire on TTL", "error", derr)
		}
	}
}
