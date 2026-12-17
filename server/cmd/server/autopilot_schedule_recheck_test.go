package main

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/scheduler"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestScheduleRecheckBeforeDispatch(t *testing.T) {
	ctx := t.Context()
	for _, tc := range []struct {
		name, cron, zone string
		want             int
	}{
		{"postponed", "0 11 * * *", "UTC", 0},
		{"timezone", "0 10 * * *", "Asia/Tokyo", 0},
		{"same slot", "0 19 * * *", "Asia/Tokyo", 1},
		{"unchanged", "0 10 * * *", "UTC", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trigger, _, svc := setupAutopilotScheduleJob(t, "0 10 * * *")
			job := scheduler.AutopilotScheduleDispatchJob(testPool, db.New(testPool), svc, 0)
			now := time.Date(2025, 1, 10, 10, 2, 0, 0, time.UTC)
			if _, err := testPool.Exec(ctx, "UPDATE autopilot_trigger SET created_at=$1 WHERE id=$2", now.Add(-time.Hour), trigger.ID); err != nil {
				t.Fatal(err)
			}
			scopes, err := job.Scopes(ctx, now)
			if err != nil {
				t.Fatal(err)
			}
			for _, scope := range scopes {
				if scope.ID != util.UUIDToString(trigger.ID) {
					continue
				}
				plans, err := job.PlansForScope(ctx, scope, now, scheduler.LatestPlanInfo{})
				if err != nil || len(plans) != 1 {
					t.Fatalf("plans=%v err=%v", plans, err)
				}
				if _, err = testPool.Exec(ctx, "UPDATE autopilot_trigger SET cron_expression=$1,timezone=$2 WHERE id=$3", tc.cron, tc.zone, trigger.ID); err != nil {
					t.Fatal(err)
				}
				result, err := job.Handler(ctx, scheduler.HandlerInput{Scope: scope, PlanTime: plans[0], Attempt: 1})
				if err != nil {
					t.Fatal(err)
				}
				var runs int
				if err := testPool.QueryRow(ctx, "SELECT count(*) FROM autopilot_run WHERE trigger_id=$1", trigger.ID).Scan(&runs); err != nil {
					t.Fatal(err)
				}
				if runs != tc.want {
					t.Errorf("got %d runs, want %d", runs, tc.want)
				}
				if tc.want == 0 && result.Result["skipped_reason"] != "schedule_changed" {
					t.Errorf("result=%v", result.Result)
				}
				return
			}
			t.Fatal("missing schedule scope")
		})
	}
}
