package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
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

// Get returns the cached user_id for a token hash. ok=false on cache miss
// or any Redis error — a dead Redis must not take down auth.
func (c *PATCache) Get(ctx context.Context, hash string) (userID string, ok bool) {
	if c == nil {
		return "", false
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

// workspaceTokenCachePrefix keeps workspace tokens (mwt_) in their own key
// space, so an entry is only ever read back together with its workspace.
const workspaceTokenCachePrefix = "mul:auth:wst:"

func workspaceTokenCacheKey(hash string) string { return workspaceTokenCachePrefix + hash }

// WorkspaceTokenIdentity is what a workspace token resolves to: its owner and
// the one workspace it is confined to.
type WorkspaceTokenIdentity struct {
	UserID      string `json:"u"`
	WorkspaceID string `json:"w"`
}

// GetWorkspaceToken returns the cached identity for a workspace token hash.
// ok=false on a miss, a revoked marker, a Redis error, or an entry missing
// either half: the caller falls back to the database rather than authenticate
// a token without its workspace.
func (c *PATCache) GetWorkspaceToken(ctx context.Context, hash string) (WorkspaceTokenIdentity, bool) {
	if c == nil {
		return WorkspaceTokenIdentity{}, false
	}
	v, err := c.rdb.Get(ctx, workspaceTokenCacheKey(hash)).Result()
	if err != nil {
		if !errors.Is(err, redis.Nil) {
			slog.Warn("pat_cache: workspace token get failed; falling back to DB", "error", err)
		}
		return WorkspaceTokenIdentity{}, false
	}
	if v == patRevokedValue {
		return WorkspaceTokenIdentity{}, false
	}
	var id WorkspaceTokenIdentity
	if err := json.Unmarshal([]byte(v), &id); err != nil || id.UserID == "" || id.WorkspaceID == "" {
		slog.Warn("pat_cache: malformed workspace token entry; falling back to DB", "error", err)
		return WorkspaceTokenIdentity{}, false
	}
	return id, true
}

// SetWorkspaceToken populates an absent entry with a workspace token's
// identity. The TTL contract is the same as Set's.
func (c *PATCache) SetWorkspaceToken(ctx context.Context, hash string, id WorkspaceTokenIdentity, ttl time.Duration) {
	if c == nil || ttl <= 0 || id.UserID == "" || id.WorkspaceID == "" {
		return
	}
	raw, err := json.Marshal(id)
	if err != nil {
		slog.Warn("pat_cache: workspace token marshal failed", "error", err)
		return
	}
	if err := c.rdb.SetNX(ctx, workspaceTokenCacheKey(hash), raw, ttl).Err(); err != nil {
		slog.Warn("pat_cache: workspace token set failed", "error", err)
	}
}

// Invalidate marks hash revoked, whichever kind of token it belongs to. Called
// after a token's revocation commits so the revoke takes effect immediately
// rather than waiting for the TTL.
func (c *PATCache) Invalidate(ctx context.Context, hash string) {
	if c == nil {
		return
	}
	stale := []string{legacyPATCacheKey(hash)}
	for _, key := range []string{patCacheKey(hash), workspaceTokenCacheKey(hash)} {
		if err := c.rdb.Set(ctx, key, patRevokedValue, AuthCacheTTL).Err(); err != nil {
			slog.Warn("pat_cache: invalidate failed; deleting", "error", err)
			stale = append(stale, key)
		}
	}
	// One key per DEL: the keys can hash to different cluster slots.
	for _, k := range stale {
		if err := c.rdb.Del(ctx, k).Err(); err != nil {
			slog.Warn("pat_cache: delete failed; entry will expire on TTL", "error", err)
		}
	}
}
