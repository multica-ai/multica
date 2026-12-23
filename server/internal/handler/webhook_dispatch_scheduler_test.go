package handler

import (
	"context"
	"testing"
	"time"
)

func TestWebhookDispatchSchedule_BurstThenPacedThenFull(t *testing.T) {
	s := DefaultWebhookDispatchSchedule()
	now := time.Unix(1_700_000_000, 0)
	var tat time.Time
	reserve := func() WebhookDispatchSlot {
		slot, next := s.slot(tat, now)
		if !slot.Full {
			tat = next
		}
		return slot
	}
	for i := 1; i <= 60; i++ {
		if slot := reserve(); slot.Full || slot.Delay != 0 {
			t.Fatalf("burst delivery %d: %+v, want immediate", i, slot)
		}
	}
	for i := 61; i <= 360; i++ {
		want := time.Duration(i-60) * time.Second
		if slot := reserve(); slot.Full || slot.Delay != want {
			t.Fatalf("delivery %d: %+v, want delay %v", i, slot, want)
		}
	}
	full := reserve()
	if !full.Full || full.RetryAfter != time.Second {
		t.Fatalf("delivery 361: %+v, want full with 1s retry", full)
	}
	if again := reserve(); again != full {
		t.Fatalf("a full reserve must not book a slot: %+v then %+v", full, again)
	}
	now = now.Add(time.Second)
	if slot := reserve(); slot.Full || slot.Delay != 5*time.Minute {
		t.Fatalf("after one slot drains: %+v, want delay 5m", slot)
	}
}

func TestMemoryWebhookDispatchScheduler(t *testing.T) {
	exerciseWebhookDispatchScheduler(t, NewMemoryWebhookDispatchScheduler(testWebhookDispatchSchedule))

	off := NewMemoryWebhookDispatchScheduler(WebhookDispatchSchedule{})
	for range 3 {
		if slot := off.Reserve(context.Background(), "k"); slot != (WebhookDispatchSlot{}) {
			t.Fatalf("zero limit must disable pacing: %+v", slot)
		}
	}
}

func TestRedisWebhookDispatchScheduler(t *testing.T) {
	rdb := newRedisTestClient(t)
	exerciseWebhookDispatchScheduler(t, NewRedisWebhookDispatchScheduler(rdb, testWebhookDispatchSchedule))

	if err := rdb.Close(); err != nil {
		t.Fatalf("close Redis client: %v", err)
	}
	down := NewRedisWebhookDispatchScheduler(rdb, testWebhookDispatchSchedule)
	if slot := down.Reserve(context.Background(), "k"); slot != (WebhookDispatchSlot{}) {
		t.Fatalf("Redis errors must fail open: %+v", slot)
	}
}

// Two immediate slots, then one per second, queue capped at three seconds.
var testWebhookDispatchSchedule = WebhookDispatchSchedule{Limit: 2, Window: 2 * time.Second, MaxDelay: 3 * time.Second}

func exerciseWebhookDispatchScheduler(t *testing.T, s WebhookDispatchScheduler) {
	t.Helper()
	ctx := context.Background()
	near := func(got, want time.Duration) bool {
		return got >= want-200*time.Millisecond && got <= want
	}
	for i, want := range []time.Duration{0, 0, time.Second, 2 * time.Second, 3 * time.Second} {
		if check := s.Check(ctx, "trigger"); check.Full {
			t.Fatalf("check before reserve %d: %+v", i+1, check)
		}
		if slot := s.Reserve(ctx, "trigger"); slot.Full || !near(slot.Delay, want) {
			t.Fatalf("reserve %d: %+v, want delay ~%v", i+1, slot, want)
		}
	}
	check := s.Check(ctx, "trigger")
	if !check.Full || !near(check.RetryAfter, time.Second) {
		t.Fatalf("check on a full queue: %+v, want full with ~1s retry", check)
	}
	if slot := s.Reserve(ctx, "trigger"); !slot.Full {
		t.Fatalf("reserve on a full queue: %+v, want full", slot)
	}
	// Neither the check nor the refused reserve booked a slot.
	if again := s.Check(ctx, "trigger"); !again.Full || !near(again.RetryAfter, time.Second) {
		t.Fatalf("full queue moved after refusals: %+v", again)
	}
	if slot := s.Reserve(ctx, "other"); slot.Full || slot.Delay != 0 {
		t.Fatalf("another trigger must have its own budget: %+v", slot)
	}
}
