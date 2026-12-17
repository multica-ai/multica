package main

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/scheduler"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestScheduleEditBoundary(t *testing.T) {
	ctx := t.Context()
	q := db.New(testPool)
	for _, tc := range []struct {
		name, old, cron, zone string
		want                  int
	}{
		{"cron", "0 20 * * *", "0 10 * * *", "UTC", 0},
		{"timezone", "0 11 * * *", "0 11 * * *", "Europe/Paris", 0},
		{"unchanged", "0 10 * * *", "0 10 * * *", "UTC", 1},
		// A TZ=/CRON_TZ= prefix overrides the timezone column, so changing only
		// the column leaves the effective schedule alone and keeps catch-up.
		{"TZ prefix ignores column", "TZ=UTC 0 10 * * *", "TZ=UTC 0 10 * * *", "Asia/Tokyo", 1},
		{"CRON_TZ prefix ignores column", "CRON_TZ=UTC 0 10 * * *", "CRON_TZ=UTC 0 10 * * *", "Asia/Tokyo", 1},
		// TZ=Local defers to the column, so a column change is a real edit.
		{"TZ=Local follows column", "TZ=Local 0 11 * * *", "TZ=Local 0 11 * * *", "Europe/Paris", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trigger, _, svc := setupAutopilotScheduleJob(t, tc.old)
			// Replay a tick on a winter day before the edit, with a trigger already
			// present at 09:00 UTC. Paris 11:00 and UTC 10:00 are the same slot.
			now := time.Date(2025, 1, 10, 10, 2, 0, 0, time.UTC)
			if _, err := testPool.Exec(ctx, "UPDATE autopilot_trigger SET created_at=$1 WHERE id=$2", now.Add(-time.Hour), trigger.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := q.UpdateAutopilotTrigger(ctx, db.UpdateAutopilotTriggerParams{
				ID:             trigger.ID,
				CronExpression: pgtype.Text{String: tc.cron, Valid: true},
				Timezone:       pgtype.Text{String: tc.zone, Valid: true},
				Label:          pgtype.Text{String: "renamed", Valid: true},
			}); err != nil {
				t.Fatal(err)
			}
			job := scheduler.AutopilotScheduleDispatchJob(testPool, q, svc, 0)
			scopes, err := job.Scopes(ctx, now)
			if err != nil {
				t.Fatal(err)
			}
			for _, scope := range scopes {
				if scope.ID != util.UUIDToString(trigger.ID) {
					continue
				}
				for _, last := range []scheduler.LatestPlanInfo{{}, {Found: true, Status: "SUCCESS", PlanTime: now.Add(-time.Hour)}} {
					plans, err := job.PlansForScope(ctx, scope, now, last)
					if err != nil || len(plans) != tc.want {
						t.Errorf("history=%v plans=%v want=%d err=%v", last.Found, plans, tc.want, err)
					}
				}
				return
			}
			t.Fatal("missing schedule scope")
		})
	}
}
