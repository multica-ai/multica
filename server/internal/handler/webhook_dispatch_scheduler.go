package handler

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// WebhookDispatchSchedule paces webhook dispatch per trigger. Each trigger
// dispatches at most Limit deliveries per Window, with bursts of up to Limit.
// Deliveries over that rate wait for a later slot; once the next slot is more
// than MaxDelay away the trigger's queue is full and ingress answers 429.
type WebhookDispatchSchedule struct {
	Limit    int // zero disables pacing
	Window   time.Duration
	MaxDelay time.Duration
}

// DefaultWebhookDispatchSchedule keeps the historical per-trigger budget
// (60/min, bursts of 60) and caps a trigger's queue at five minutes of it.
func DefaultWebhookDispatchSchedule() WebhookDispatchSchedule {
	return WebhookDispatchSchedule{Limit: 60, Window: time.Minute, MaxDelay: 5 * time.Minute}
}

// WebhookDispatchSlot is the outcome of a Check or Reserve.
type WebhookDispatchSlot struct {
	// Delay is how long the delivery must wait before it may dispatch.
	Delay time.Duration
	// Full means the trigger's queue already holds MaxDelay of work and
	// nothing was reserved. RetryAfter says when a slot opens again.
	Full       bool
	RetryAfter time.Duration
}

// WebhookDispatchScheduler hands out dispatch slots at ingress, so a delivery
// is queued with the time it may run and the worker never has to defer it.
// Both methods fail open (no delay, not full) when the backend is unavailable.
type WebhookDispatchScheduler interface {
	// Check reports whether Reserve would succeed now, without booking.
	Check(ctx context.Context, key string) WebhookDispatchSlot
	// Reserve books the next slot unless the queue is full.
	Reserve(ctx context.Context, key string) WebhookDispatchSlot
}

// slot applies GCRA to one key. tat is the stored "theoretical arrival time":
// the slot the next delivery would get if no burst allowance were left. The
// returned time is the tat to store when the slot is booked.
func (s WebhookDispatchSchedule) slot(tat, now time.Time) (WebhookDispatchSlot, time.Time) {
	interval := s.Window / time.Duration(s.Limit)
	burst := interval * time.Duration(s.Limit-1)
	if tat.Before(now) {
		tat = now
	}
	delay := max(tat.Sub(now)-burst, 0)
	if delay > s.MaxDelay {
		return WebhookDispatchSlot{Full: true, RetryAfter: delay - s.MaxDelay}, tat
	}
	return WebhookDispatchSlot{Delay: delay}, tat.Add(interval)
}

// ── In-memory implementation ────────────────────────────────────────────────

// memoryWebhookDispatchScheduler is for single-node deployments and tests.
type memoryWebhookDispatchScheduler struct {
	cfg       WebhookDispatchSchedule
	mu        sync.Mutex
	tat       map[string]time.Time
	lastSweep time.Time
}

func NewMemoryWebhookDispatchScheduler(cfg WebhookDispatchSchedule) WebhookDispatchScheduler {
	return &memoryWebhookDispatchScheduler{cfg: cfg, tat: make(map[string]time.Time)}
}

func (s *memoryWebhookDispatchScheduler) Check(_ context.Context, key string) WebhookDispatchSlot {
	return s.evaluate(key, false)
}

func (s *memoryWebhookDispatchScheduler) Reserve(_ context.Context, key string) WebhookDispatchSlot {
	return s.evaluate(key, true)
}

func (s *memoryWebhookDispatchScheduler) evaluate(key string, reserve bool) WebhookDispatchSlot {
	if s.cfg.Limit <= 0 {
		return WebhookDispatchSlot{}
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Sub(s.lastSweep) >= time.Minute {
		// A tat in the past means the key holds no reservations.
		for k, tat := range s.tat {
			if tat.Before(now) {
				delete(s.tat, k)
			}
		}
		s.lastSweep = now
	}
	slot, next := s.cfg.slot(s.tat[key], now)
	if reserve && !slot.Full {
		s.tat[key] = next
	}
	return slot
}

// ── Redis implementation ────────────────────────────────────────────────────

const webhookDispatchKeyPrefix = "mul:webhook:dispatch:"

// webhookDispatchSlotSrc is WebhookDispatchSchedule.slot on Redis, in
// milliseconds, so every replica books from the same per-trigger tat.
//
//	KEYS[1] = tat key
//	ARGV[1] = now, ARGV[2] = interval, ARGV[3] = burst, ARGV[4] = max delay
//	ARGV[5] = "1" to book the slot
//
// Returns {full, ms}: ms is the delay, or the retry-after when full. The key
// expires once its tat passes, which is when it stops affecting the result.
const webhookDispatchSlotSrc = `
local key = KEYS[1]
local now = tonumber(ARGV[1])
local interval = tonumber(ARGV[2])
local burst = tonumber(ARGV[3])
local max_delay = tonumber(ARGV[4])
local tat = tonumber(redis.call('GET', key) or '0')
if tat < now then
    tat = now
end
local delay = tat - now - burst
if delay < 0 then
    delay = 0
end
if delay > max_delay then
    return {1, delay - max_delay}
end
if ARGV[5] == '1' then
    redis.call('SET', key, tat + interval, 'PX', tat + interval - now)
end
return {0, delay}
`

var webhookDispatchSlotScript = redis.NewScript(webhookDispatchSlotSrc)

type redisWebhookDispatchScheduler struct {
	cfg WebhookDispatchSchedule
	rdb redis.UniversalClient
}

func NewRedisWebhookDispatchScheduler(rdb redis.UniversalClient, cfg WebhookDispatchSchedule) WebhookDispatchScheduler {
	return &redisWebhookDispatchScheduler{cfg: cfg, rdb: rdb}
}

func (s *redisWebhookDispatchScheduler) Check(ctx context.Context, key string) WebhookDispatchSlot {
	return s.evaluate(ctx, key, false)
}

func (s *redisWebhookDispatchScheduler) Reserve(ctx context.Context, key string) WebhookDispatchSlot {
	return s.evaluate(ctx, key, true)
}

func (s *redisWebhookDispatchScheduler) evaluate(ctx context.Context, key string, reserve bool) WebhookDispatchSlot {
	if s.cfg.Limit <= 0 || s.rdb == nil {
		return WebhookDispatchSlot{}
	}
	interval := s.cfg.Window / time.Duration(s.cfg.Limit)
	book := "0"
	if reserve {
		book = "1"
	}
	res, err := webhookDispatchSlotScript.Run(ctx, s.rdb, []string{webhookDispatchKeyPrefix + key},
		time.Now().UnixMilli(),
		interval.Milliseconds(),
		(interval * time.Duration(s.cfg.Limit-1)).Milliseconds(),
		s.cfg.MaxDelay.Milliseconds(),
		book,
	).Int64Slice()
	if err != nil || len(res) != 2 {
		// Pacing is a safety net; Redis trouble must not drop deliveries.
		slog.Warn("webhook dispatch scheduler unavailable; failing open", "error", err)
		return WebhookDispatchSlot{}
	}
	ms := time.Duration(res[1]) * time.Millisecond
	if res[0] == 1 {
		return WebhookDispatchSlot{Full: true, RetryAfter: ms}
	}
	return WebhookDispatchSlot{Delay: ms}
}
