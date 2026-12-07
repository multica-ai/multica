package cache

import (
	"sync"
	"sync/atomic"
	"time"
)

type entry[V any] struct {
	val       V
	expiresAt int64 // unix nano
}

// TTLCache is a lightweight, bounded, concurrency-safe in-memory TTL cache
// designed for hot metadata & read-through projections with explicit
// event-driven invalidation.
type TTLCache[K comparable, V any] struct {
	mu      sync.RWMutex
	items   map[K]entry[V]
	maxSize int
	ttl     time.Duration
	hits    atomic.Int64
	misses  atomic.Int64
}

// NewTTLCache creates a bounded TTL cache.
func NewTTLCache[K comparable, V any](maxSize int, ttl time.Duration) *TTLCache[K, V] {
	if maxSize <= 0 {
		maxSize = 4096
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &TTLCache[K, V]{
		items:   make(map[K]entry[V], min(maxSize, 256)),
		maxSize: maxSize,
		ttl:     ttl,
	}
}

func (c *TTLCache[K, V]) Get(key K) (V, bool) {
	var zero V
	if c == nil {
		return zero, false
	}
	now := time.Now().UnixNano()
	c.mu.RLock()
	e, ok := c.items[key]
	c.mu.RUnlock()
	if !ok || now >= e.expiresAt {
		c.misses.Add(1)
		return zero, false
	}
	c.hits.Add(1)
	return e.val, true
}

func (c *TTLCache[K, V]) Set(key K, val V) {
	c.SetWithTTL(key, val, c.ttl)
}

func (c *TTLCache[K, V]) SetWithTTL(key K, val V, ttl time.Duration) {
	if c == nil {
		return
	}
	if ttl <= 0 {
		ttl = c.ttl
	}
	now := time.Now().UnixNano()
	c.mu.Lock()
	if len(c.items) >= c.maxSize {
		// Evict expired entries first; if still full, drop ~25% arbitrarily.
		for k, e := range c.items {
			if now >= e.expiresAt {
				delete(c.items, k)
			}
		}
		if len(c.items) >= c.maxSize {
			drop := c.maxSize / 4
			for k := range c.items {
				delete(c.items, k)
				drop--
				if drop <= 0 {
					break
				}
			}
		}
	}
	c.items[key] = entry[V]{val: val, expiresAt: now + ttl.Nanoseconds()}
	c.mu.Unlock()
}

func (c *TTLCache[K, V]) Delete(key K) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.items, key)
	c.mu.Unlock()
}

func (c *TTLCache[K, V]) DeleteWhere(pred func(K) bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	for k := range c.items {
		if pred(k) {
			delete(c.items, k)
		}
	}
	c.mu.Unlock()
}

func (c *TTLCache[K, V]) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.items)
	c.mu.Unlock()
}

func (c *TTLCache[K, V]) Stats() (hits, misses int64, size int) {
	if c == nil {
		return 0, 0, 0
	}
	c.mu.RLock()
	size = len(c.items)
	c.mu.RUnlock()
	return c.hits.Load(), c.misses.Load(), size
}

// WorkspaceUserKey indexes per-(workspace, user) hot metadata such as
// workspace membership roles or private-project visibility sets.
type WorkspaceUserKey struct {
	WorkspaceID string
	UserID      string
}
