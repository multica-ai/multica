package scheduler

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func latestWindowFixture(kind string, now time.Time) (*autopilotScheduleCache, Scope) {
	expr := "* * * * *"
	if kind == "workday" {
		expr = "* * * * 1-5"
	}
	cache := newAutopilotScheduleCache()
	cache.replace(map[string]autopilotTriggerConfig{"trigger": {
		CronExpression: expr, Timezone: "Asia/Shanghai", Calendar: kind, CreatedAt: now.Add(-24 * time.Hour),
	}})
	return cache, Scope{ID: "trigger"}
}

func TestAutopilotLatestWindowHighFrequency(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	for _, kind := range []string{"none", "workday", "holiday"} {
		day := 24
		if kind == "holiday" {
			day = 25
		}
		for _, minute := range []int{0, 16 * 60, 1023, 1024, 1025, 18 * 60, 23 * 60} {
			now := time.Date(2026, 9, day, 0, minute, 0, 0, loc)
			for _, history := range []string{"new", "plan", "last_fired"} {
				t.Run(fmt.Sprintf("%s/%02d:%02d/%s", kind, now.Hour(), now.Minute(), history), func(t *testing.T) {
					cache, scope := latestWindowFixture(kind, now)
					latest := LatestPlanInfo{}
					if history == "plan" {
						latest = LatestPlanInfo{Found: true, PlanTime: now.Add(-24 * time.Hour)}
					}
					if history == "last_fired" {
						cfg, _ := cache.get(scope.ID)
						cfg.LastFiredAt = now.Add(-24 * time.Hour)
						cache.replace(map[string]autopilotTriggerConfig{scope.ID: cfg})
					}
					hook := autopilotPlansForScope(cache, 0)
					plans, err := hook(context.Background(), scope, now, latest)
					if err != nil || len(plans) != 1 || !plans[0].Equal(now) {
						t.Fatalf("plans=%v err=%v want latest=%s", plans, err, now)
					}
					// A stored plan at that minute must not be planned a second time.
					plans, err = hook(context.Background(), scope, now, LatestPlanInfo{Found: true, PlanTime: now})
					if err != nil || len(plans) != 0 {
						t.Fatalf("duplicate plans=%v err=%v", plans, err)
					}
				})
			}
		}
	}
}

func TestAutopilotLatestWindowLateness(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	for _, kind := range []string{"none", "workday", "holiday"} {
		day := 24
		if kind == "holiday" {
			day = 25
		}
		fire := time.Date(2026, 9, day, 9, 0, 0, 0, loc)
		for _, age := range []time.Duration{5*time.Minute - time.Nanosecond, 5 * time.Minute, 5*time.Minute + time.Nanosecond, 24*time.Hour + time.Nanosecond} {
			t.Run(fmt.Sprintf("%s/%s", kind, age), func(t *testing.T) {
				now := fire.Add(age)
				cache, scope := latestWindowFixture(kind, now)
				cfg, _ := cache.get(scope.ID)
				// Pin this date for none; calendar cron requires wildcard day/month.
				cfg.CronExpression = "0 9 * * *"
				if kind == "none" {
					cfg.CronExpression = "0 9 24 9 *"
				}
				if kind == "workday" {
					cfg.CronExpression = "0 9 * * 1-5"
				}
				cache.replace(map[string]autopilotTriggerConfig{scope.ID: cfg})
				plans, err := autopilotPlansForScope(cache, 0)(context.Background(), scope, now, LatestPlanInfo{})
				if err != nil {
					t.Fatal(err)
				}
				want := 0
				if age <= 5*time.Minute {
					want = 1
				}
				// At +24h calendar kinds may legitimately have a new daily run.
				if age > 24*time.Hour && kind == "holiday" {
					want = 1
				}
				if len(plans) != want {
					t.Fatalf("plans=%v want %d", plans, want)
				}
				if want == 1 && age <= 5*time.Minute && !plans[0].Equal(fire) {
					t.Fatalf("plans=%v want=%s", plans, fire)
				}
			})
		}
	}
}

func TestAutopilotLatestWindowAnchorAndClassification(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 9, 25, 18, 0, 0, 0, loc)
	for _, anchor := range []string{"created", "last_fired", "plan"} {
		t.Run(anchor, func(t *testing.T) {
			cache, scope := latestWindowFixture("holiday", now)
			cfg, _ := cache.get(scope.ID)
			latest := LatestPlanInfo{}
			switch anchor {
			case "created":
				cfg.CreatedAt = now
			case "last_fired":
				cfg.LastFiredAt = now
			case "plan":
				latest = LatestPlanInfo{Found: true, PlanTime: now}
			}
			cache.replace(map[string]autopilotTriggerConfig{scope.ID: cfg})
			plans, err := autopilotPlansForScope(cache, 0)(context.Background(), scope, now, latest)
			if err != nil || len(plans) != 0 {
				t.Fatalf("plans=%v err=%v", plans, err)
			}
		})
	}
	for _, tc := range []struct {
		kind string
		day  int
		want bool
	}{
		{"workday", 20, true}, {"holiday", 20, false}, // swapped-in Sunday
		{"workday", 19, false}, {"holiday", 19, false}, // ordinary Saturday
		{"workday", 25, false}, {"holiday", 25, true}, // designated rest day
	} {
		t.Run(fmt.Sprintf("%s/day%d", tc.kind, tc.day), func(t *testing.T) {
			now := time.Date(2026, 9, tc.day, 18, 0, 0, 0, loc)
			cache, scope := latestWindowFixture(tc.kind, now)
			plans, err := autopilotPlansForScope(cache, 0)(context.Background(), scope, now, LatestPlanInfo{})
			if err != nil || (len(plans) == 1) != tc.want {
				t.Fatalf("plans=%v err=%v want run=%v", plans, err, tc.want)
			}
		})
	}
}

func BenchmarkAutopilotLatestWindow(b *testing.B) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	for _, kind := range []string{"none", "workday", "holiday"} {
		b.Run(kind, func(b *testing.B) {
			day := 24
			if kind == "holiday" {
				day = 25
			}
			now := time.Date(2026, 9, day, 23, 0, 0, 0, loc)
			cache, scope := latestWindowFixture(kind, now)
			hook := autopilotPlansForScope(cache, 0)
			for b.Loop() {
				plans, err := hook(context.Background(), scope, now, LatestPlanInfo{})
				if err != nil || len(plans) != 1 {
					b.Fatalf("plans=%v err=%v", plans, err)
				}
			}
		})
	}
}

func TestAutopilotLatestWindowRetainsEligibleRetry(t *testing.T) {
	now := time.Date(2026, 9, 25, 18, 0, 0, 0, time.UTC)
	for _, kind := range []string{"none", "workday", "holiday"} {
		t.Run(kind, func(t *testing.T) {
			cache, scope := latestWindowFixture(kind, now)
			latest := LatestPlanInfo{Found: true, PlanTime: now.Add(-48 * time.Hour), Status: "FAILED", Attempt: 1, MaxAttempts: 3, NextRetryAt: now}
			plans, err := autopilotPlansForScope(cache, 0)(context.Background(), scope, now, latest)
			if err != nil || len(plans) != 1 || !plans[0].Equal(latest.PlanTime) {
				t.Fatalf("retry=%v err=%v want=%s", plans, err, latest.PlanTime)
			}
		})
	}
}

func TestAutopilotLatestWindowResultCapBoundary(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	for _, kind := range []string{"none", "workday", "holiday"} {
		day := 24
		if kind == "holiday" {
			day = 25
		}
		now := time.Date(2026, 9, day, 23, 0, 0, 0, loc)
		for _, count := range []int{1023, 1024, 1025} {
			t.Run(fmt.Sprintf("%s/%d", kind, count), func(t *testing.T) {
				cache, scope := latestWindowFixture(kind, now)
				cfg, _ := cache.get(scope.ID)
				cfg.CreatedAt = now.Add(-time.Duration(count) * time.Minute)
				cache.replace(map[string]autopilotTriggerConfig{scope.ID: cfg})
				plans, err := autopilotPlansForScope(cache, 0)(context.Background(), scope, now, LatestPlanInfo{})
				if err != nil || len(plans) != 1 || !plans[0].Equal(now) {
					t.Fatalf("%d candidates: plans=%v err=%v want=%s", count, plans, err, now)
				}
			})
		}
	}
}
