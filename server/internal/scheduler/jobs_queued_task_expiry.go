package scheduler

import (
	"context"
	"time"
)

// JobNameQueuedTaskExpiry is the canonical name used in audit rows.
// Stable across releases — do not rename without a migration.
const JobNameQueuedTaskExpiry = "queued_task_expiry"

// QueuedTaskExpiryJob fails queued tasks whose runtime has been offline past
// the reconnect grace. The scan reads every task queued longer than that grace,
// however few of them expire, so one replica runs each bucket (MUL-12400). The
// tasks stay queued until a run expires them, so a missed bucket only delays
// them to the next one. A run that outlasts its bucket may overlap the next
// one; the query skips rows another run has locked. run returns how many tasks
// it expired.
func QueuedTaskExpiryJob(run func(ctx context.Context) (int, error)) JobSpec {
	return JobSpec{
		Name:              JobNameQueuedTaskExpiry,
		Cadence:           time.Minute,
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
