package scheduler

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

const testScheduleJitter = 4 * time.Minute

func TestAutopilotScheduleOffset(t *testing.T) {
	id := "0193f1d2-7a4b-7c3d-9e8f-0123456789ab"

	if got := autopilotScheduleOffset(id, "0 * * * *", 0); got != 0 {
		t.Fatalf("jitter 0: offset = %s, want 0", got)
	}
	if got := autopilotScheduleOffset(id, "15 9 * * *", testScheduleJitter); got != 0 {
		t.Fatalf("minute 15 schedule: offset = %s, want 0 (runs on time)", got)
	}
	if got := autopilotScheduleOffset(id, "not a cron", testScheduleJitter); got != 0 {
		t.Fatalf("unparseable cron: offset = %s, want 0", got)
	}
	got := autopilotScheduleOffset(id, "0 9 * * *", testScheduleJitter)
	if got < 0 || got >= testScheduleJitter {
		t.Fatalf("offset = %s, want within [0, %s)", got, testScheduleJitter)
	}
	if again := autopilotScheduleOffset(id, "*/30 * * * *", testScheduleJitter); again != got {
		t.Fatalf("offset changed between calls: %s then %s", got, again)
	}
}

// A jittered trigger fires its plan_time once the offset has passed, and the
// lateness window starts from then rather than from the plan_time.
func TestAutopilotPlansForScopeWaitsForScheduleOffset(t *testing.T) {
	id := "0193f1d2-7a4b-7c3d-9e8f-0123456789ab"
	offset := autopilotScheduleOffset(id, "0 * * * *", testScheduleJitter)
	if offset < time.Minute {
		t.Fatalf("fixture trigger offset %s is too small to tell apart from on-time dispatch; pick another ID", offset)
	}
	latest := LatestPlanInfo{Found: true, PlanTime: time.Date(2026, 9, 4, 15, 0, 0, 0, time.UTC), Status: "SUCCESS"}
	due := time.Date(2026, 9, 4, 16, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		now  time.Time
		want []time.Time
	}{
		{"at plan_time", due, nil},
		{"just before the offset", due.Add(offset - time.Nanosecond), nil},
		{"at the offset", due.Add(offset), []time.Time{due}},
		{"at the lateness bound", due.Add(offset + maxAutopilotScheduleLateness), []time.Time{due}},
		{"past the lateness bound", due.Add(offset + maxAutopilotScheduleLateness + time.Second), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plans := planJitteredAutopilotTrigger(t, id, "0 * * * *", testScheduleJitter, latest, tc.now)
			if !equalPlanTimes(plans, tc.want) {
				t.Fatalf("plans = %v, want %v", plans, tc.want)
			}
		})
	}

	// A schedule on another minute keeps firing at its plan_time.
	onTime := due.Add(15 * time.Minute)
	if plans := planJitteredAutopilotTrigger(t, id, "15 * * * *", testScheduleJitter, latest, onTime); !equalPlanTimes(plans, []time.Time{onTime}) {
		t.Fatalf("minute 15 schedule: plans = %v, want [%s]", plans, onTime.Format(time.RFC3339))
	}
}

// Triggers that share a top-of-hour cron are spread across the jitter window
// instead of all firing in the first tick, and each still fires exactly once
// with its canonical plan_time.
func TestAutopilotScheduleJitterSpreadsTopOfHourTriggers(t *testing.T) {
	const (
		triggers = 1000
		tick     = 30 * time.Second
	)
	due := time.Date(2026, 9, 4, 16, 0, 0, 0, time.UTC)
	latest := LatestPlanInfo{Found: true, PlanTime: due.Add(-time.Hour), Status: "SUCCESS"}

	ids := make([]string, triggers)
	for i := range ids {
		ids[i] = uuid.Must(uuid.NewV7()).String()
	}
	fired := make(map[string]bool, triggers)
	perTick := map[time.Time]int{}
	for now := due; now.Before(due.Add(testScheduleJitter + tick)); now = now.Add(tick) {
		for _, id := range ids {
			if fired[id] {
				continue
			}
			plans := planJitteredAutopilotTrigger(t, id, "0 * * * *", testScheduleJitter, latest, now)
			if len(plans) == 0 {
				continue
			}
			if !equalPlanTimes(plans, []time.Time{due}) {
				t.Fatalf("trigger %s: plans = %v, want [%s]", id, plans, due.Format(time.RFC3339))
			}
			fired[id] = true
			perTick[now]++
		}
	}
	if len(fired) != triggers {
		t.Fatalf("%d of %d triggers fired within the jitter window", len(fired), triggers)
	}
	ticks := int(testScheduleJitter / tick)
	limit := 2 * triggers / ticks
	for at, n := range perTick {
		if n > limit {
			t.Fatalf("tick %s dispatched %d of %d triggers, want at most %d", at.Format(time.TimeOnly), n, triggers, limit)
		}
	}
}

func TestAutopilotScheduleOffsetShortCadence(t *testing.T) {
	id := "0193f1d2-7a4b-7c3d-9e8f-0123456789ab"
	if got := autopilotScheduleOffset(id, "0 * * * *", testScheduleJitter); got == 0 {
		t.Fatal("fixture trigger ID has 0 top-of-hour offset; pick another ID")
	}

	// Sub-5-minute crons run on time even when their minute field includes 0.
	for _, expr := range []string{"* * * * *", "*/2 * * * *", "0,2 9 * * *", "0,59 * * * *", "*/7 * * * *"} {
		if got := effectiveAutopilotScheduleJitter(expr, testScheduleJitter); got != 0 {
			t.Errorf("effectiveAutopilotScheduleJitter(%q, %s) = %s, want 0", expr, testScheduleJitter, got)
		}
		if got := autopilotScheduleOffset(id, expr, testScheduleJitter); got != 0 {
			t.Errorf("autopilotScheduleOffset(%q, %s) = %s, want 0", expr, testScheduleJitter, got)
		}
	}

	capCases := []struct {
		expr   string
		jitter time.Duration
		want   time.Duration
	}{
		{"*/5 * * * *", 2 * time.Minute, 2 * time.Minute},
		{"*/5 * * * *", 4 * time.Minute, 2*time.Minute + 30*time.Second},
		{"*/5 * * * *", 6 * time.Minute, 2*time.Minute + 30*time.Second},
		{"*/15 * * * *", 4 * time.Minute, 4 * time.Minute},
		{"*/15 * * * *", 10 * time.Minute, 7*time.Minute + 30*time.Second},
		{"*/30 * * * *", 4 * time.Minute, 4 * time.Minute},
		{"*/30 * * * *", 20 * time.Minute, 15 * time.Minute},
		{"0 * * * *", 4 * time.Minute, 4 * time.Minute},
		{"0 * * * *", 45 * time.Minute, 30 * time.Minute},
		{"15 * * * *", 4 * time.Minute, 0},
		{"0 * * * *", 0, 0},
	}
	for _, tc := range capCases {
		if got := effectiveAutopilotScheduleJitter(tc.expr, tc.jitter); got != tc.want {
			t.Errorf("effectiveAutopilotScheduleJitter(%q, %s) = %s, want %s", tc.expr, tc.jitter, got, tc.want)
		}
	}
}

// Sub-5-minute crons must not drop occurrences under 30-second ticks when
// schedule jitter is enabled.
func TestAutopilotPlansForScopeShortCadenceDoesNotDropOccurrences(t *testing.T) {
	id := "0193f1d2-7a4b-7c3d-9e8f-0123456789ab"
	const tick = 30 * time.Second

	for _, tc := range []struct {
		cron     string
		interval time.Duration
		slots    int
	}{
		{"* * * * *", time.Minute, 10},
		{"*/2 * * * *", 2 * time.Minute, 5},
	} {
		t.Run(tc.cron, func(t *testing.T) {
			start := time.Date(2026, 9, 4, 16, 0, 0, 0, time.UTC)
			latest := LatestPlanInfo{Found: true, PlanTime: start.Add(-tc.interval), Status: "SUCCESS"}
			end := start.Add(time.Duration(tc.slots-1)*tc.interval + tick)

			var fired []time.Time
			for now := start; !now.After(end); now = now.Add(tick) {
				plans := planJitteredAutopilotTrigger(t, id, tc.cron, testScheduleJitter, latest, now)
				if len(plans) == 0 {
					continue
				}
				if len(plans) != 1 {
					t.Fatalf("at %s: got %d plans %v, want 1", now.Format(time.TimeOnly), len(plans), plans)
				}
				fired = append(fired, plans[0])
				latest = LatestPlanInfo{Found: true, PlanTime: plans[0], Status: "SUCCESS"}
			}

			want := make([]time.Time, tc.slots)
			for i := range want {
				want[i] = start.Add(time.Duration(i) * tc.interval)
			}
			if !equalPlanTimes(fired, want) {
				t.Fatalf("fired = %v, want %v", fired, want)
			}
		})
	}
}

// A 5-minute schedule caps jitter at half its period (2m30s) so that even with
// worst-case 30-second tick lag, each slot fires and AdvanceTriggerNextRun
// points at the immediate next 5-minute slot without skipping.
func TestAutopilotScheduleJitterCapsFiveMinuteCadence(t *testing.T) {
	const (
		expr    = "*/5 * * * *"
		capMax  = 2*time.Minute + 30*time.Second
		tickLag = 30 * time.Second
	)
	planTime := time.Date(2026, 9, 4, 16, 0, 0, 0, time.UTC)
	latest := LatestPlanInfo{Found: true, PlanTime: planTime.Add(-5 * time.Minute), Status: "SUCCESS"}
	wantNext := planTime.Add(5 * time.Minute)

	var sawAboveTwoMin bool
	for range 200 {
		id := uuid.Must(uuid.NewV7()).String()

		smallOffset := autopilotScheduleOffset(id, expr, 2*time.Minute)
		if smallOffset < 0 || smallOffset >= 2*time.Minute {
			t.Fatalf("trigger %s with 2m jitter: offset = %s, want within [0, 2m)", id, smallOffset)
		}

		offset := autopilotScheduleOffset(id, expr, testScheduleJitter)
		if offset < 0 || offset >= capMax {
			t.Fatalf("trigger %s with %s jitter: offset = %s, want within [0, %s)", id, testScheduleJitter, offset, capMax)
		}
		if offset >= 2*time.Minute {
			sawAboveTwoMin = true
		}

		dispatchNow := planTime.Add(offset + tickLag)
		plans := planJitteredAutopilotTrigger(t, id, expr, testScheduleJitter, latest, dispatchNow)
		if !equalPlanTimes(plans, []time.Time{planTime}) {
			t.Fatalf("trigger %s at %s: plans = %v, want [%s]", id, dispatchNow.Format(time.TimeOnly), plans, planTime.Format(time.TimeOnly))
		}
		next, ok := advancedNextRun(expr, "UTC", planTime, dispatchNow)
		if !ok || !next.Equal(wantNext) {
			t.Fatalf("trigger %s advancedNextRun at %s = (%s, %v), want (%s, true)",
				id, dispatchNow.Format(time.TimeOnly), next.Format(time.TimeOnly), ok, wantNext.Format(time.TimeOnly))
		}
	}
	if !sawAboveTwoMin {
		t.Fatal("expected at least one of 200 triggers to receive an offset in [2m, 2m30s)")
	}
}

func equalPlanTimes(got, want []time.Time) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if !got[i].Equal(want[i]) {
			return false
		}
	}
	return true
}
