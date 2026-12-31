package scheduler

import (
	"context"
	"time"
)

// JobNameIssueNotifySweep is the canonical name used in audit rows.
// Stable across releases — do not rename without a migration.
const JobNameIssueNotifySweep = "issue_notify_sweep"

// IssueNotifySweepJob delivers agent results whose request finished without a
// completion event being handled (MUL-10815, MUL-11687). They wait in
// issue_pending_report, so a missed bucket only delays a notification to the
// next one. One replica runs each bucket, so the per-issue checks do not
// multiply with the replica count (MUL-10967). run returns how many results it
// delivered.
func IssueNotifySweepJob(run func(ctx context.Context) (int, error)) JobSpec {
	return JobSpec{
		Name:              JobNameIssueNotifySweep,
		Cadence:           5 * time.Minute,
		CatchUpMode:       CatchUpLatestOnly,
		CatchUpWindow:     time.Hour,
		RunTimeout:        time.Minute,
		StaleTimeout:      2 * time.Minute,
		HeartbeatInterval: 20 * time.Second,
		AllowStaleReentry: true,
		MaxAttempts:       1,
		Scopes:            StaticScopes(ScopeGlobal),
		Handler: func(ctx context.Context, _ HandlerInput) (HandlerResult, error) {
			settled, err := run(ctx)
			return HandlerResult{RowsAffected: int64(settled)}, err
		},
	}
}
