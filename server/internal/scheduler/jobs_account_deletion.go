package scheduler

import (
	"context"
	"time"
)

// JobNameAccountDeletionCleanup is the canonical name used in audit rows.
// Stable across releases — do not rename without a migration.
const JobNameAccountDeletionCleanup = "account_deletion_cleanup"

// AccountDeletionCleanupJob finishes account deletions (MUL-10578). The
// deletion request starts the cleanup itself; this tick picks up whatever
// that pass did not finish, after a crash, a failed step or a restart. run
// claims due deletions and returns how many it handled. Each deletion carries
// its own lease, so a tick that overlaps a running pass never processes the
// same account twice.
func AccountDeletionCleanupJob(run func(ctx context.Context) int) JobSpec {
	return JobSpec{
		Name:              JobNameAccountDeletionCleanup,
		Cadence:           time.Minute,
		CatchUpMode:       CatchUpLatestOnly,
		CatchUpWindow:     time.Hour,
		RunTimeout:        15 * time.Minute,
		StaleTimeout:      20 * time.Minute,
		HeartbeatInterval: 30 * time.Second,
		AllowStaleReentry: true,
		MaxAttempts:       1,
		Scopes:            StaticScopes(ScopeGlobal),
		Handler: func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
			claimed := run(ctx)
			return HandlerResult{RowsAffected: int64(claimed)}, nil
		},
	}
}
