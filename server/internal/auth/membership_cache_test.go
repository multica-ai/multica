package auth

import (
	"context"
	"testing"
	"time"
)

func TestMembershipCache_NilSafe(t *testing.T) {
	var c *MembershipCache // nil
	ctx := context.Background()

	if c.Get(ctx, "any-user", "any-workspace") {
		t.Fatal("nil cache must miss")
	}
	c.Set(ctx, "any-user", "any-workspace") // no panic
	c.Invalidate(ctx, "any-user", "any-workspace") // no panic
}

func TestNewMembershipCache_NilRedisReturnsNil(t *testing.T) {
	if c := NewMembershipCache(nil); c != nil {
		t.Fatalf("NewMembershipCache(nil) must return nil, got %#v", c)
	}
}

func TestMembershipCache_SetGetInvalidate(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewMembershipCache(rdb)
	if c == nil {
		t.Fatal("NewMembershipCache returned nil")
	}
	ctx := context.Background()

	if c.Get(ctx, "user-1", "ws-1") {
		t.Fatal("expected miss before set")
	}

	c.Set(ctx, "user-1", "ws-1")
	if !c.Get(ctx, "user-1", "ws-1") {
		t.Fatal("expected hit after set")
	}

	c.Invalidate(ctx, "user-1", "ws-1")
	if c.Get(ctx, "user-1", "ws-1") {
		t.Fatal("expected miss after invalidate")
	}
}

// A lookup that read the member row before a removal committed must not
// re-cache the membership after Invalidate, whichever write lands first.
func TestMembershipCache_StaleFillCannotOutliveInvalidate(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewMembershipCache(rdb)
	ctx := context.Background()

	// The stale fill lands after the revocation.
	c.Invalidate(ctx, "user-1", "ws-1")
	c.Set(ctx, "user-1", "ws-1")
	if c.Get(ctx, "user-1", "ws-1") {
		t.Fatal("a fill after Invalidate must not re-cache the membership")
	}

	// The stale fill lands before the revocation.
	c.Set(ctx, "user-2", "ws-1")
	c.Invalidate(ctx, "user-2", "ws-1")
	if c.Get(ctx, "user-2", "ws-1") {
		t.Fatal("Invalidate must replace an earlier fill")
	}

	ttl, err := rdb.TTL(ctx, membershipKey("user-1", "ws-1")).Result()
	if err != nil {
		t.Fatalf("TTL: %v", err)
	}
	if ttl <= 0 || ttl > MembershipCacheTTL+time.Second {
		t.Fatalf("revoked marker TTL = %v, want ~%v", ttl, MembershipCacheTTL)
	}
}

// Servers still on v1 read any present v1 key as a member, so the revoked
// marker must stay out of v1 keys, and Invalidate must clear the v1 entry
// those servers filled.
func TestMembershipCache_InvalidateClearsLegacyKeyWithoutWritingIt(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewMembershipCache(rdb)
	ctx := context.Background()

	legacy := legacyMembershipKey("user-1", "ws-1")
	if err := rdb.Set(ctx, legacy, "1", MembershipCacheTTL).Err(); err != nil {
		t.Fatalf("seed legacy key: %v", err)
	}
	c.Invalidate(ctx, "user-1", "ws-1")
	if n, err := rdb.Exists(ctx, legacy).Result(); err != nil || n != 0 {
		t.Fatalf("legacy key exists = %d (err %v), want deleted", n, err)
	}

	c.Invalidate(ctx, "user-2", "ws-1")
	if n, err := rdb.Exists(ctx, legacyMembershipKey("user-2", "ws-1")).Result(); err != nil || n != 0 {
		t.Fatalf("Invalidate wrote a legacy key (exists = %d, err %v)", n, err)
	}
	c.Set(ctx, "user-3", "ws-1")
	if n, err := rdb.Exists(ctx, legacyMembershipKey("user-3", "ws-1")).Result(); err != nil || n != 0 {
		t.Fatalf("Set wrote a legacy key (exists = %d, err %v)", n, err)
	}
}

func TestMembershipCache_SetKeepsExistingEntry(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewMembershipCache(rdb)
	ctx := context.Background()

	c.Set(ctx, "user-1", "ws-1")
	if err := rdb.Expire(ctx, membershipKey("user-1", "ws-1"), time.Minute).Err(); err != nil {
		t.Fatalf("expire: %v", err)
	}
	c.Set(ctx, "user-1", "ws-1")
	ttl, err := rdb.TTL(ctx, membershipKey("user-1", "ws-1")).Result()
	if err != nil {
		t.Fatalf("TTL: %v", err)
	}
	if ttl > time.Minute {
		t.Fatalf("second Set refreshed the entry (TTL %v); it must only fill an absent key", ttl)
	}
}

func TestMembershipCache_TTL(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewMembershipCache(rdb)
	if c == nil {
		t.Fatal("NewMembershipCache returned nil")
	}
	ctx := context.Background()

	c.Set(ctx, "user-T", "ws-T")
	ttl, err := rdb.TTL(ctx, membershipKey("user-T", "ws-T")).Result()
	if err != nil {
		t.Fatalf("TTL: %v", err)
	}
	if ttl <= 0 || ttl > MembershipCacheTTL+time.Second {
		t.Fatalf("unexpected TTL %v (want ~%v)", ttl, MembershipCacheTTL)
	}
}

func TestMembershipCache_IsolatesKeysByUser(t *testing.T) {
	rdb := newRedisTestClient(t)
	c := NewMembershipCache(rdb)
	if c == nil {
		t.Fatal("NewMembershipCache returned nil")
	}
	ctx := context.Background()

	c.Set(ctx, "user-A", "ws-1")
	c.Set(ctx, "user-B", "ws-1")

	if !c.Get(ctx, "user-A", "ws-1") {
		t.Fatal("user-A should be cached")
	}
	if !c.Get(ctx, "user-B", "ws-1") {
		t.Fatal("user-B should be cached")
	}

	c.Invalidate(ctx, "user-A", "ws-1")
	if c.Get(ctx, "user-A", "ws-1") {
		t.Fatal("user-A should be invalidated")
	}
	if !c.Get(ctx, "user-B", "ws-1") {
		t.Fatal("user-B should still be cached")
	}
}
