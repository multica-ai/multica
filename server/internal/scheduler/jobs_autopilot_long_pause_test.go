package scheduler

import (
	"context"
	"testing"
	"time"
)

// planAutopilotTrigger runs the autopilot PlansForScope hook for a single
// trigger whose last stored plan_time is lastPlan.
func planAutopilotTrigger(t *testing.T, cron string, lastPlan, now time.Time) []time.Time {
	t.Helper()
	return planJitteredAutopilotTrigger(t, "trigger", cron, 0,
		LatestPlanInfo{Found: true, PlanTime: lastPlan, Status: "SUCCESS"}, now)
}

// planJitteredAutopilotTrigger runs the PlansForScope hook for one trigger
// with the given ID and schedule jitter.
func planJitteredAutopilotTrigger(
	t *testing.T, triggerID, cron string, jitter time.Duration, latest LatestPlanInfo, now time.Time,
) []time.Time {
	t.Helper()
	cache := newAutopilotScheduleCache()
	cache.replace(map[string]autopilotTriggerConfig{
		triggerID: {TriggerID: triggerID, CronExpression: cron, Timezone: "UTC"},
	})
	plans, err := autopilotPlansForScope(cache, jitter)(
		context.Background(),
		Scope{Kind: ScopeKindAutopilotTrigger, ID: triggerID},
		now,
		latest,
	)
	if err != nil {
		t.Fatalf("plans hook: %v", err)
	}
	return plans
}

// Dense cron schedules must resume even when the pause exceeds the
// occurrence enumerator's 1024-entry cap (#8939).
func TestAutopilotPlansForScopeDenseCronAfterLongPause(t *testing.T) {
	now := time.Date(2026, 9, 4, 16, 5, 10, 0, time.UTC)

	cases := []struct {
		name     string
		cron     string
		lastPlan time.Time
		want     time.Time
	}{
		{
			name:     "every minute, 18h pause (1080 occurrences)",
			cron:     "* * * * *",
			lastPlan: time.Date(2026, 9, 3, 22, 5, 0, 0, time.UTC),
			want:     time.Date(2026, 9, 4, 16, 5, 0, 0, time.UTC),
		},
		{
			name:     "every minute, 3-day pause",
			cron:     "* * * * *",
			lastPlan: time.Date(2026, 9, 1, 16, 5, 0, 0, time.UTC),
			want:     time.Date(2026, 9, 4, 16, 5, 0, 0, time.UTC),
		},
		{
			name:     "every minute, short pause",
			cron:     "* * * * *",
			lastPlan: time.Date(2026, 9, 4, 15, 55, 0, 0, time.UTC),
			want:     time.Date(2026, 9, 4, 16, 5, 0, 0, time.UTC),
		},
		{
			name:     "every two minutes, 18h pause (540 occurrences)",
			cron:     "*/2 * * * *",
			lastPlan: time.Date(2026, 9, 3, 22, 5, 0, 0, time.UTC),
			want:     time.Date(2026, 9, 4, 16, 4, 0, 0, time.UTC),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plans := planAutopilotTrigger(t, tc.cron, tc.lastPlan, now)
			if len(plans) != 1 || !plans[0].Equal(tc.want) {
				t.Fatalf("plans = %v, want [%s]", plans, tc.want.Format(time.RFC3339))
			}
		})
	}
}

// An already-stuck trigger must recover on the next tick and keep firing
// without a cron change or trigger recreation.
func TestAutopilotStuckTriggerSelfHealsWithoutManualRecovery(t *testing.T) {
	// Reproduce the stale anchor reported in #8939.
	firstTick := time.Date(2026, 9, 4, 16, 5, 10, 0, time.UTC)
	silentSince := time.Date(2026, 9, 3, 22, 5, 0, 0, time.UTC)

	plans := planAutopilotTrigger(t, "* * * * *", silentSince, firstTick)
	wantFirst := time.Date(2026, 9, 4, 16, 5, 0, 0, time.UTC)
	if len(plans) != 1 || !plans[0].Equal(wantFirst) {
		t.Fatalf("first tick after the fix: plans = %v, want [%s]", plans, wantFirst.Format(time.RFC3339))
	}

	// The dispatch stores plan_time, so the next tick resumes from the
	// healed anchor and keeps firing on the normal minute cadence.
	nextTick := firstTick.Add(time.Minute)
	wantNext := wantFirst.Add(time.Minute)
	plans = planAutopilotTrigger(t, "* * * * *", plans[0], nextTick)
	if len(plans) != 1 || !plans[0].Equal(wantNext) {
		t.Fatalf("second tick: plans = %v, want [%s]", plans, wantNext.Format(time.RFC3339))
	}
}

// Preserve the existing behavior for future and already-claimed anchors:
// wait for a later occurrence instead of moving the anchor backwards.
func TestAutopilotPlansForScopeDoesNotRewindAnchor(t *testing.T) {
	now := time.Date(2026, 9, 4, 16, 5, 10, 0, time.UTC)
	current := time.Date(2026, 9, 4, 16, 5, 0, 0, time.UTC)
	future := current.Add(6 * time.Hour)

	if plans := planAutopilotTrigger(t, "* * * * *", future, now); len(plans) != 0 {
		t.Fatalf("future anchor: plans = %v, want none", plans)
	}
	// An anchor exactly at `now` is a healthy already-claimed slot: stay
	// quiet this tick (no duplicate claim of the same occurrence) and fire
	// the next one.
	if plans := planAutopilotTrigger(t, "* * * * *", now, now); len(plans) != 0 {
		t.Fatalf("anchor at now: plans = %v, want none this tick", plans)
	}
	next := current.Add(time.Minute)
	if plans := planAutopilotTrigger(t, "* * * * *", current, now.Add(time.Minute)); len(plans) != 1 || !plans[0].Equal(next) {
		t.Fatalf("steady state past an anchor at now: plans = %v, want [%s]", plans, next.Format(time.RFC3339))
	}
	if plans := planAutopilotTrigger(t, "* * * * *", future, future); len(plans) != 0 {
		t.Fatalf("clock reaches the stored anchor: plans = %v, want none", plans)
	}
	firstDue := future.Add(time.Minute)
	if plans := planAutopilotTrigger(t, "* * * * *", future, firstDue); len(plans) != 1 || !plans[0].Equal(firstDue) {
		t.Fatalf("clock passes the stored anchor: plans = %v, want [%s]", plans, firstDue.Format(time.RFC3339))
	}
}

// TestAutopilotPlansForScopeKeepsLatenessGuard pins the stale catch-up rule
// the fix must not loosen: the latest due occurrence fires only while it is
// at most maxAutopilotScheduleLateness old.
func TestAutopilotPlansForScopeKeepsLatenessGuard(t *testing.T) {
	lastPlan := time.Date(2026, 9, 4, 15, 0, 0, 0, time.UTC)
	due := time.Date(2026, 9, 4, 16, 0, 0, 0, time.UTC)

	if plans := planAutopilotTrigger(t, "0 * * * *", lastPlan, due.Add(maxAutopilotScheduleLateness)); len(plans) != 1 || !plans[0].Equal(due) {
		t.Fatalf("exactly at the lateness bound: plans = %v, want [%s]", plans, due.Format(time.RFC3339))
	}
	if plans := planAutopilotTrigger(t, "0 * * * *", lastPlan, due.Add(maxAutopilotScheduleLateness+time.Second)); len(plans) != 0 {
		t.Fatalf("past the lateness bound: plans = %v, want none", plans)
	}
}

// During the New York fall-back, 01:30 occurs at both 05:30 and 06:30 UTC.
// Fixed daily slots fire once. An edit at the first instant cannot replay
// it during the repeated hour, but the next day's 01:30 is eligible.
func TestAutopilotScheduleEditPreservesRetriesAndNextSlot(t *testing.T) {
	first := time.Date(2025, 11, 2, 5, 30, 0, 0, time.UTC)
	second := first.Add(time.Hour)
	tomorrow := second.Add(24 * time.Hour)
	cache := newAutopilotScheduleCache()
	cache.replace(map[string]autopilotTriggerConfig{"t": {CronExpression: "30 1 * * *", Timezone: "America/New_York", ScheduleChangedAt: first, LastFiredAt: first.Add(-24 * time.Hour)}})
	plan := autopilotPlansForScope(cache, 0)
	for _, tc := range []struct {
		name   string
		now    time.Time
		latest LatestPlanInfo
		want   time.Time
	}{
		{"exclusive boundary", first.Add(time.Minute), LatestPlanInfo{}, time.Time{}},
		{"repeated hour", second.Add(time.Minute), LatestPlanInfo{}, time.Time{}},
		{"next occurrence", tomorrow.Add(time.Minute), LatestPlanInfo{}, tomorrow},
		{"retry", first.Add(time.Minute), LatestPlanInfo{Found: true, PlanTime: first.Add(-24 * time.Hour), Status: "FAILED", Attempt: 1, MaxAttempts: 3}, first.Add(-24 * time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := plan(t.Context(), Scope{ID: "t"}, tc.now, tc.latest)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want.IsZero() && len(got) == 0 {
				return
			}
			if len(got) != 1 || !got[0].Equal(tc.want) {
				t.Fatalf("plans %v, want %v", got, tc.want)
			}
		})
	}
}
