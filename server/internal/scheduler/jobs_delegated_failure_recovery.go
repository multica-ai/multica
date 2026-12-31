package scheduler

import (
	"context"
	"time"
)

// JobNameDelegatedFailureRecovery is the canonical name used in audit rows.
// Stable across releases — do not rename without a migration.
const JobNameDelegatedFailureRecovery = "delegated_failure_recovery"

// DelegatedFailureRecoveryJob replays durable delegated-failure recovery
// signals that no executable coordinator task has picked up. The signals live
// on the comment table, so a missed bucket only delays a replay to the next
// one. The candidate scan reads every unsettled signal and its cost does not
// depend on how many replicas run it, so one replica runs each bucket
// (MUL-11202). run returns how many signals it replayed or exhausted.
func DelegatedFailureRecoveryJob(run func(ctx context.Context) (int, error)) JobSpec {
	return JobSpec{
		Name:              JobNameDelegatedFailureRecovery,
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
			changed, err := run(ctx)
			return HandlerResult{RowsAffected: int64(changed)}, err
		},
	}
}
