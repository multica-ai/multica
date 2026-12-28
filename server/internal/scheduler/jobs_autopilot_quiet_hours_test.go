package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestAdvancedNextRunWithQuietHours(t *testing.T) {
	quiet := service.CheckinQuietHours{
		Enabled:  true,
		Start:    "23:00",
		End:      "08:00",
		Timezone: "Asia/Shanghai",
	}

	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}

	// Hourly cron at 22:00 CST (14:00 UTC): next slot 23:00 CST falls in quiet
	// hours [23:00, 08:00), so it defers to 08:00 CST next day (00:00 UTC).
	now := time.Date(2026, 12, 23, 22, 0, 0, 0, loc).UTC()
	next, ok := advancedNextRunWithQuietHours("0 * * * *", "Asia/Shanghai", now, now, quiet)
	if !ok {
		t.Fatalf("expected ok=true")
	}
	want := time.Date(2026, 12, 24, 8, 0, 0, 0, loc).UTC()
	if !next.Equal(want) {
		t.Fatalf("got next=%s, want %s", next.In(loc), want.In(loc))
	}

	// Daily 02:00 CST with 23:00-08:00 quiet hours: before 08:00 on Dec 23
	// (anchor Dec 22 10:00), next run is Dec 23 08:00 CST; after firing at
	// Dec 23 08:00 CST, next run is Dec 24 08:00 CST (never skips 8 days to Jan 1).
	before := time.Date(2026, 12, 22, 10, 0, 0, 0, loc).UTC()
	nextDaily, ok := advancedNextRunWithQuietHours("0 2 * * *", "Asia/Shanghai", before, before, quiet)
	if !ok {
		t.Fatalf("expected ok=true for daily 02:00")
	}
	wantDec23 := time.Date(2026, 12, 23, 8, 0, 0, 0, loc).UTC()
	if !nextDaily.Equal(wantDec23) {
		t.Fatalf("daily 02:00 before quiet end: got %s, want %s", nextDaily.In(loc), wantDec23.In(loc))
	}

	afterFire := time.Date(2026, 12, 23, 8, 0, 0, 0, loc).UTC()
	nextAfterFire, ok := advancedNextRunWithQuietHours("0 2 * * *", "Asia/Shanghai", afterFire, afterFire, quiet)
	if !ok {
		t.Fatalf("expected ok=true after 08:00 fire")
	}
	wantDec24 := time.Date(2026, 12, 24, 8, 0, 0, 0, loc).UTC()
	if !nextAfterFire.Equal(wantDec24) {
		t.Fatalf("daily 02:00 after 08:00 fire: got %s, want %s", nextAfterFire.In(loc), wantDec24.In(loc))
	}

	// When quiet hours are disabled, next slot stays 23:00 CST.
	disabled := quiet
	disabled.Enabled = false
	nextNoQuiet, ok := advancedNextRunWithQuietHours("0 * * * *", "Asia/Shanghai", now, now, disabled)
	if !ok {
		t.Fatalf("expected ok=true when disabled")
	}
	wantNoQuiet := time.Date(2026, 12, 23, 23, 0, 0, 0, loc).UTC()
	if !nextNoQuiet.Equal(wantNoQuiet) {
		t.Fatalf("got next=%s, want %s", nextNoQuiet.In(loc), wantNoQuiet.In(loc))
	}
}

func TestAutopilotPlansForScope_QuietHoursDeferral(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	quiet := service.CheckinQuietHours{
		Enabled:  true,
		Start:    "23:00",
		End:      "08:00",
		Timezone: "Asia/Shanghai",
	}

	t.Run("daily 02:00 defers to 08:00 and runs exactly once", func(t *testing.T) {
		cache := newAutopilotScheduleCache()
		scope := Scope{Kind: ScopeKindAutopilotTrigger, ID: "trig-daily-2am"}
		cache.replace(map[string]autopilotTriggerConfig{
			scope.ID: {
				TriggerID:      scope.ID,
				CronExpression: "0 2 * * *",
				Timezone:       "Asia/Shanghai",
				CreatedAt:      time.Date(2026, 12, 22, 10, 0, 0, 0, loc).UTC(),
				QuietHours:     quiet,
			},
		})
		planner := autopilotPlansForScope(cache, 0)

		// At 02:00 CST (inside quiet hours): must not fire.
		plans, err := planner(context.Background(), scope, time.Date(2026, 12, 23, 2, 0, 0, 0, loc).UTC(), LatestPlanInfo{})
		if err != nil {
			t.Fatalf("plan at 02:00: %v", err)
		}
		if len(plans) != 0 {
			t.Fatalf("at 02:00 inside quiet hours: got %v, want 0 plans", plans)
		}

		// At 07:59 CST (still inside quiet hours): must not fire.
		plans, err = planner(context.Background(), scope, time.Date(2026, 12, 23, 7, 59, 0, 0, loc).UTC(), LatestPlanInfo{})
		if err != nil {
			t.Fatalf("plan at 07:59: %v", err)
		}
		if len(plans) != 0 {
			t.Fatalf("at 07:59 inside quiet hours: got %v, want 0 plans", plans)
		}

		// At 08:00 CST (quiet window ends): must emit exactly 1 deferred plan at 08:00 CST.
		wantPlan := time.Date(2026, 12, 23, 8, 0, 0, 0, loc).UTC()
		plans, err = planner(context.Background(), scope, wantPlan, LatestPlanInfo{})
		if err != nil {
			t.Fatalf("plan at 08:00: %v", err)
		}
		if len(plans) != 1 || !plans[0].Equal(wantPlan) {
			t.Fatalf("at 08:00 quiet end: got %v, want [%s]", plans, wantPlan.In(loc))
		}

		// At 08:01 CST after 08:00 plan already ran: must not fire a second time.
		plans, err = planner(context.Background(), scope, time.Date(2026, 12, 23, 8, 1, 0, 0, loc).UTC(), LatestPlanInfo{
			Found:    true,
			PlanTime: wantPlan,
		})
		if err != nil {
			t.Fatalf("plan at 08:01: %v", err)
		}
		if len(plans) != 0 {
			t.Fatalf("at 08:01 after running: got %v, want 0 plans", plans)
		}
	})

	t.Run("trigger created after 02:00 inside quiet hours waits for next day", func(t *testing.T) {
		cache := newAutopilotScheduleCache()
		scope := Scope{Kind: ScopeKindAutopilotTrigger, ID: "trig-created-3am"}
		cache.replace(map[string]autopilotTriggerConfig{
			scope.ID: {
				TriggerID:      scope.ID,
				CronExpression: "0 2 * * *",
				Timezone:       "Asia/Shanghai",
				CreatedAt:      time.Date(2026, 12, 23, 3, 0, 0, 0, loc).UTC(),
				QuietHours:     quiet,
			},
		})
		planner := autopilotPlansForScope(cache, 0)

		plans, err := planner(context.Background(), scope, time.Date(2026, 12, 23, 8, 0, 0, 0, loc).UTC(), LatestPlanInfo{})
		if err != nil {
			t.Fatalf("plan at 08:00: %v", err)
		}
		if len(plans) != 0 {
			t.Fatalf("trigger created after 02:00 should not fire same day 08:00, got %v", plans)
		}
	})

	t.Run("hourly and every-minute crons collapse overnight backlog to one 08:00 run", func(t *testing.T) {
		for _, expr := range []string{"0 * * * *", "* * * * *"} {
			cache := newAutopilotScheduleCache()
			scope := Scope{Kind: ScopeKindAutopilotTrigger, ID: "trig-" + expr}
			cache.replace(map[string]autopilotTriggerConfig{
				scope.ID: {
					TriggerID:      scope.ID,
					CronExpression: expr,
					Timezone:       "Asia/Shanghai",
					CreatedAt:      time.Date(2026, 12, 22, 22, 0, 0, 0, loc).UTC(),
					QuietHours:     quiet,
				},
			})
			planner := autopilotPlansForScope(cache, 0)
			lastRun := LatestPlanInfo{
				Found:    true,
				PlanTime: time.Date(2026, 12, 22, 22, 0, 0, 0, loc).UTC(),
			}

			// Quiet at 03:00 CST
			plans, err := planner(context.Background(), scope, time.Date(2026, 12, 23, 3, 0, 0, 0, loc).UTC(), lastRun)
			if err != nil || len(plans) != 0 {
				t.Fatalf("%s at 03:00: plans=%v err=%v, want empty", expr, plans, err)
			}

			// Single catch-up at 08:00 CST
			wantPlan := time.Date(2026, 12, 23, 8, 0, 0, 0, loc).UTC()
			plans, err = planner(context.Background(), scope, wantPlan, lastRun)
			if err != nil || len(plans) != 1 || !plans[0].Equal(wantPlan) {
				t.Fatalf("%s at 08:00: plans=%v err=%v, want [%s]", expr, plans, err, wantPlan.In(loc))
			}
		}
	})

	t.Run("overnight quiet window ending before midnight still defers when tick runs past midnight", func(t *testing.T) {
		lateQuiet := service.CheckinQuietHours{
			Enabled:  true,
			Start:    "23:59",
			End:      "23:57",
			Timezone: "Asia/Shanghai",
		}
		cache := newAutopilotScheduleCache()
		scope := Scope{Kind: ScopeKindAutopilotTrigger, ID: "trig-overnight-midnight"}
		cache.replace(map[string]autopilotTriggerConfig{
			scope.ID: {
				TriggerID:      scope.ID,
				CronExpression: "0 12 * * *",
				Timezone:       "Asia/Shanghai",
				CreatedAt:      time.Date(2026, 12, 21, 10, 0, 0, 0, loc).UTC(),
				QuietHours:     lateQuiet,
			},
		})
		planner := autopilotPlansForScope(cache, 0)

		// Quiet window [Dec 21 23:59, Dec 22 23:57) ends 3m30s before this tick
		// (within maxAutopilotScheduleLateness = 5m), across local midnight.
		tickAt := time.Date(2026, 12, 23, 0, 0, 30, 0, loc).UTC()
		wantPlan := time.Date(2026, 12, 22, 23, 57, 0, 0, loc).UTC()
		plans, err := planner(context.Background(), scope, tickAt, LatestPlanInfo{})
		if err != nil {
			t.Fatalf("plan at 00:00:30: %v", err)
		}
		if len(plans) != 1 || !plans[0].Equal(wantPlan) {
			t.Fatalf("at 00:00:30 across midnight: got %v, want [%s]", plans, wantPlan.In(loc))
		}
	})
}
