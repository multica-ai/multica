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
