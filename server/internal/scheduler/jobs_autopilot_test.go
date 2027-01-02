package scheduler

import (
	"testing"
	"time"
)

// TestAdvancedNextRunStrictlyAfterPlanTime is the regression guard for
// MUL-3749's boundary case: the post-dispatch next_run_at write-back must
// land on the slot AFTER the one that just fired, even when this app
// instance's local clock lags the DB clock that judged the plan due.
// Anchoring naively on time.Now() alone could recompute the just-fired
// slot; advancedNextRun floors the anchor at plan_time to prevent it.
// Uses the reported scenario: hourly cron in America/New_York, fired slot
// 03:00 EDT (07:00 UTC), next slot 04:00 EDT (08:00 UTC).
func TestAdvancedNextRunStrictlyAfterPlanTime(t *testing.T) {
	const cron = "0 * * * *"
	const tz = "America/New_York"
	planTime := time.Date(2026, 6, 26, 7, 0, 0, 0, time.UTC)
	want := time.Date(2026, 6, 26, 8, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		now  time.Time
	}{
		{"app clock lags the fired slot (skew)", planTime.Add(-90 * time.Second)},
		{"app clock exactly on the fired slot", planTime},
		{"app clock just after the fired slot (normal)", planTime.Add(5 * time.Second)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := advancedNextRun(cron, tz, "none", planTime, tc.now)
			if !ok {
				t.Fatal("expected ok=true for a valid cron/timezone")
			}
			if !got.Equal(want) {
				t.Fatalf("got %s, want %s", got.Format(time.RFC3339), want.Format(time.RFC3339))
			}
			if !got.After(planTime) {
				t.Fatalf("next_run_at %s must be strictly after the fired plan_time %s",
					got.Format(time.RFC3339), planTime.Format(time.RFC3339))
			}
		})
	}
}

// TestAdvancedNextRunInvalidInputsSignalFallback verifies the helper
// reports ok=false (so the handler falls back to the last_fired_at-only
// bump) when the cron or timezone cannot be parsed.
func TestAdvancedNextRunInvalidInputsSignalFallback(t *testing.T) {
	planTime := time.Date(2026, 6, 26, 7, 0, 0, 0, time.UTC)
	if _, ok := advancedNextRun("not a cron", "UTC", "none", planTime, planTime); ok {
		t.Fatal("expected ok=false for an invalid cron expression")
	}
	if _, ok := advancedNextRun("0 * * * *", "Mars/Olympus", "none", planTime, planTime); ok {
		t.Fatal("expected ok=false for an invalid timezone")
	}
}

// The candidate budget must not suppress the post-dispatch display update across long holiday gaps.
func TestAdvancedNextRunCalendarLongGap(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	fired := time.Date(2026, 1, 3, 23, 59, 0, 0, loc)
	want := time.Date(2026, 2, 15, 0, 0, 0, 0, loc)
	got, ok := advancedNextRun("* * * * *", "Asia/Shanghai", "holiday", fired, fired)
	if !ok || !got.Equal(want) {
		t.Fatalf("next=%s ok=%v want=%s", got, ok, want)
	}
}

func TestCalendarPlanWindowAtFirstHolidayMinute(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 9, 25, 0, 0, 0, 0, loc)
	got, err := planOccurrencesForTrigger(autopilotTriggerConfig{
		CronExpression: "* * * * *", Timezone: "Asia/Shanghai", Calendar: "holiday",
	}, now.Add(-24*time.Hour), now)
	if err != nil || len(got) != 1 || !got[0].Equal(now) {
		t.Fatalf("24h due window=%v err=%v want=%s", got, err, now)
	}
}
