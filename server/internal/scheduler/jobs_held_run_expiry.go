package scheduler

import (
	"context"
	"time"
)

// JobNameHeldRunExpiry is the canonical name used in audit rows.
// Stable across releases — do not rename without a migration.
const JobNameHeldRunExpiry = "held_run_expiry"

// HeldRunExpiryJob cancels runs that waited a day for their person's two-step
// verification. They wait until a run cancels them, so a missed bucket only
// delays them to the next one. run returns how many it cancelled.
func HeldRunExpiryJob(run func(ctx context.Context) (int, error)) JobSpec {
	return JobSpec{
		Name:              JobNameHeldRunExpiry,
		Cadence:           5 * time.Minute,
		CatchUpMode:       CatchUpLatestOnly,
		CatchUpWindow:     time.Hour,
		RunTimeout:        4 * time.Minute,
		StaleTimeout:      5 * time.Minute,
		HeartbeatInterval: 30 * time.Second,
		AllowStaleReentry: true,
		MaxAttempts:       1,
		Scopes:            StaticScopes(ScopeGlobal),
		Handler: func(ctx context.Context, _ HandlerInput) (HandlerResult, error) {
			expired, err := run(ctx)
			return HandlerResult{RowsAffected: int64(expired)}, err
		},
	}
}
