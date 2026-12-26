package scheduler

import (
	"context"
	"github.com/multica-ai/multica/server/internal/service"
	"testing"
	"time"
)

func TestWeeklyExclusionsPlanBoundary(t *testing.T) {
	cfg := autopilotTriggerConfig{CronExpression: "0 9 * * 0", Timezone: "Asia/Shanghai", Calendar: service.CalendarNone, Exclusions: service.WeeklyExclusions{ExcludeSwapWorkdays: true}}
	for _, tc := range []struct {
		day   string
		count int
	}{{"2026-09-20", 0}, {"2026-10-04", 1}, {"2026-10-11", 1}, {"2027-01-03", 1}, {"2028-01-02", 0}} {
		at, _ := time.Parse(time.RFC3339, tc.day+"T01:00:00Z")
		plans, err := planOccurrencesForTrigger(cfg, at.Add(-time.Minute), at)
		if err != nil || len(plans) != tc.count {
			t.Fatalf("%s: %v %v", tc.day, plans, err)
		}
	}
	next, ok := advancedNextRun(cfg.CronExpression, cfg.Timezone, cfg.Calendar, time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC), time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC), cfg.Exclusions)
	if !ok || next.Format(time.RFC3339) != "2026-09-27T01:00:00Z" {
		t.Fatal(next, ok)
	}
}

func TestWeeklyExclusionsClearNextRunBeyondCoverage(t *testing.T) {
	at := time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)
	next, ok := advancedNextRun("0 9 * * 0", "Asia/Shanghai", service.CalendarNone, at, at, service.WeeklyExclusions{ExcludeHolidays: true})
	if !ok || !next.IsZero() {
		t.Fatalf("must clear exhausted next_run_at: %v %v", next, ok)
	}
}

func TestWeeklyExclusionsNoReplayOnCalendarReload(t *testing.T) {
	cache := newAutopilotScheduleCache()
	before := time.Date(2025, 11, 3, 9, 0, 0, 0, time.UTC)
	cache.replace(map[string]autopilotTriggerConfig{"t": {CronExpression: "0 9 * * 1-5", Timezone: "UTC", Calendar: service.CalendarNone, Exclusions: service.WeeklyExclusions{ExcludeHolidays: true}, CreatedAt: before.Add(-time.Hour)}})
	plans, err := autopilotPlansForScope(cache, 0)(context.Background(), Scope{ID: "t"}, before, LatestPlanInfo{})
	if err != nil || len(plans) != 0 {
		t.Fatalf("historical date replayed after calendar reload: %v %v", plans, err)
	}
}
