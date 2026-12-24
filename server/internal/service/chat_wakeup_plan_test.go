package service

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestChatWakeupPlan(t *testing.T) {
	const maxSeconds = 9_223_372_036 // Largest whole number of seconds that fits in a time.Duration.
	now := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	cond := json.RawMessage(`{"type":"run","task_id":"x"}`)
	at := now.Add(3 * time.Hour)
	past := now.Add(-time.Minute)
	farExpiry := now.Add(8 * 24 * time.Hour)

	for _, tc := range []struct {
		name    string
		in      ChatWakeupInput
		wantErr string
		check   func(t *testing.T, p chatWakeupPlan)
	}{
		{name: "nothing set", in: ChatWakeupInput{}, wantErr: "exactly one"},
		{name: "condition and reminder", in: ChatWakeupInput{Condition: cond, AfterSeconds: 60}, wantErr: "exactly one"},
		{
			name: "condition waits a day by default and checks now",
			in:   ChatWakeupInput{Condition: cond},
			check: func(t *testing.T, p chatWakeupPlan) {
				if p.kind != "condition" || !p.nextEval.Equal(now) || !p.expiresAt.Equal(now.Add(24*time.Hour)) {
					t.Fatalf("plan = %+v", p)
				}
			},
		},
		{
			name: "reminder ends when it fires",
			in:   ChatWakeupInput{At: &at},
			check: func(t *testing.T, p chatWakeupPlan) {
				if p.kind != "at" || !p.fireAt.Time.Equal(at) || !p.expiresAt.Equal(at) || !p.nextEval.Equal(at) {
					t.Fatalf("plan = %+v", p)
				}
			},
		},
		{name: "reminder rejects a deadline", in: ChatWakeupInput{AfterSeconds: 60, ExpiresInSeconds: 3600}, wantErr: "ends when it fires"},
		{name: "reminder in the past", in: ChatWakeupInput{At: &past}, wantErr: "future"},
		{name: "negative reminder", in: ChatWakeupInput{AfterSeconds: -1}, wantErr: "future"},
		{name: "reminder too far out", in: ChatWakeupInput{AfterSeconds: 30*24*3600 + 1}, wantErr: "Autopilot"},
		{
			name: "reminder exactly 30 days out",
			in:   ChatWakeupInput{AfterSeconds: 30 * 24 * 3600},
			check: func(t *testing.T, p chatWakeupPlan) {
				want := now.Add(30 * 24 * time.Hour)
				if !p.fireAt.Time.Equal(want) || !p.nextEval.Equal(want) || !p.expiresAt.Equal(want) {
					t.Fatalf("plan = %+v", p)
				}
			},
		},
		// These inputs wrap to a short positive delay or a roughly 30-minute interval in nanoseconds.
		{name: "reminder wraps", in: ChatWakeupInput{AfterSeconds: 18_446_744_074}, wantErr: "too large"},
		{name: "expiry wraps", in: ChatWakeupInput{IntervalSeconds: 1800, ExpiresInSeconds: 18_446_744_074}, wantErr: "too large"},
		{name: "interval wraps", in: ChatWakeupInput{IntervalSeconds: 18_446_745_874}, wantErr: "too large"},
		{name: "negative interval wraps", in: ChatWakeupInput{IntervalSeconds: -18_446_742_274}, wantErr: "10 minutes"},
		{name: "interval exceeds duration", in: ChatWakeupInput{IntervalSeconds: maxSeconds + 1}, wantErr: "too large"},
		{
			name: "maximum interval checks at the earlier deadline",
			in:   ChatWakeupInput{IntervalSeconds: maxSeconds, ExpiresInSeconds: 7*24*3600 + 60},
			check: func(t *testing.T, p chatWakeupPlan) {
				want := now.Add(7*24*time.Hour + time.Minute)
				if !p.interval.Valid || p.interval.Int64 != maxSeconds || !p.nextEval.Equal(want) || !p.expiresAt.Equal(want) {
					t.Fatalf("plan = %+v", p)
				}
			},
		},
		{name: "expiry beyond grace period", in: ChatWakeupInput{Condition: cond, ExpiresInSeconds: 7*24*3600 + 61}, wantErr: "7 days"},
		{name: "negative expiry", in: ChatWakeupInput{Condition: cond, ExpiresInSeconds: -1}, wantErr: "must be positive"},
		{name: "check too often", in: ChatWakeupInput{IntervalSeconds: 300}, wantErr: "10 minutes"},
		{name: "check too many times", in: ChatWakeupInput{IntervalSeconds: 600}, wantErr: "at most 100"},
		{
			name: "check starts one interval out",
			in:   ChatWakeupInput{IntervalSeconds: 1800, ExpiresInSeconds: 6 * 3600},
			check: func(t *testing.T, p chatWakeupPlan) {
				if p.kind != "check" || !p.nextEval.Equal(now.Add(30*time.Minute)) || !p.expiresAt.Equal(now.Add(6*time.Hour)) {
					t.Fatalf("plan = %+v", p)
				}
			},
		},
		{name: "wait longer than a week", in: ChatWakeupInput{Condition: cond, ExpiresAt: &farExpiry}, wantErr: "7 days"},
		{name: "deadline in the past", in: ChatWakeupInput{Condition: cond, ExpiresAt: &past}, wantErr: "future"},
		{name: "both deadlines", in: ChatWakeupInput{Condition: cond, ExpiresAt: &at, ExpiresInSeconds: 60}, wantErr: "not both"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := tc.in.plan(now)
			if tc.wantErr != "" {
				if !errors.Is(err, ErrChatWakeupInput) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want input error containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, p)
		})
	}
}
