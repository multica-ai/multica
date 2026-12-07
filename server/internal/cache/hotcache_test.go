package cache

import (
	"testing"
	"time"
)

func TestTTLCacheGetSetInvalidate(t *testing.T) {
	c := NewTTLCache[string, string](4, 50*time.Millisecond)
	if _, ok := c.Get("missing"); ok {
		t.Fatalf("expected cache miss")
	}
	c.Set("a", "1")
	if v, ok := c.Get("a"); !ok || v != "1" {
		t.Fatalf("expected hit 1, got %q (%v)", v, ok)
	}
	c.Delete("a")
	if _, ok := c.Get("a"); ok {
		t.Fatalf("expected miss after delete")
	}
	c.SetWithTTL("short", "x", 15*time.Millisecond)
	time.Sleep(25 * time.Millisecond)
	if _, ok := c.Get("short"); ok {
		t.Fatalf("expected expiration")
	}
}

func TestHotCachesInvalidateForEvent(t *testing.T) {
	hc := NewHotCaches()
	hc.ResponseJSON.Set("issues:ws1:u1:q", []byte(`[]`))
	hc.ResponseJSON.Set("projects:ws1:u1:", []byte(`{}`))
	hc.ResponseJSON.Set("issues:ws2:u1:q", []byte(`[]`))
	hc.NoDeferredForRuntime.Set("rt1", true)

	// High-frequency task:message must NOT flush read caches or runtime idle markers
	hc.InvalidateForEvent("task:message", "ws1")
	if _, ok := hc.ResponseJSON.Get("issues:ws1:u1:q"); !ok {
		t.Fatalf("task:message should not evict issues cache")
	}
	if _, ok := hc.NoDeferredForRuntime.Get("rt1"); !ok {
		t.Fatalf("task:message should not evict runtime idle marker")
	}

	// issue:updated evicts ws1 issues + projects but leaves ws2 intact
	hc.InvalidateForEvent("issue:updated", "ws1")
	if _, ok := hc.ResponseJSON.Get("issues:ws1:u1:q"); ok {
		t.Fatalf("expected ws1 issues cache evicted")
	}
	if _, ok := hc.ResponseJSON.Get("projects:ws1:u1:"); ok {
		t.Fatalf("expected ws1 projects cache evicted")
	}
	if _, ok := hc.ResponseJSON.Get("issues:ws2:u1:q"); !ok {
		t.Fatalf("ws2 issues cache must remain intact")
	}

	// task:queued evicts NoDeferredForRuntime
	hc.InvalidateForEvent("task:queued", "ws1")
	if _, ok := hc.NoDeferredForRuntime.Get("rt1"); ok {
		t.Fatalf("expected runtime idle marker evicted on task:queued")
	}
}
