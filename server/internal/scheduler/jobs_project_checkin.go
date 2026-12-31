package scheduler

import (
	"context"
	"time"
)

type ProjectCheckinDispatcher interface{ Tick(context.Context) error }

// ProjectCheckinJob evaluates due Project proactive check-ins ("主动巡检").
// Zero-token pre-checks run in SQL so unchanged projects incur no LLM calls.
func ProjectCheckinJob(dispatcher ProjectCheckinDispatcher) JobSpec {
	return JobSpec{
		Name: "project_checkin_dispatch", Cadence: 30 * time.Second, CatchUpMode: CatchUpLatestOnly, CatchUpWindow: time.Hour,
		RunTimeout: 45 * time.Second, StaleTimeout: time.Minute, HeartbeatInterval: 10 * time.Second,
		AllowStaleReentry: true, MaxAttempts: 1, Scopes: StaticScopes(ScopeGlobal),
		Handler: func(ctx context.Context, _ HandlerInput) (HandlerResult, error) {
			return HandlerResult{}, dispatcher.Tick(ctx)
		},
	}
}
