package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// JobNameVerificationCodeCleanup is the canonical name used in audit rows.
// Stable across releases — do not rename without a migration.
const JobNameVerificationCodeCleanup = "verification_code_cleanup"

const (
	verificationCodeSendCleanupBatchSize = 5000
	// Caps one run at 1M send records so a backlog drains over several runs.
	verificationCodeSendCleanupMaxBatches = 200
)

// VerificationCodeCleanupJob deletes the verification code rows that are no
// longer used: expired codes, lockouts that are over, and send records whose
// 24 hours have passed (MUL-12648). Each of these deletes reads rows of every
// address, so they run here, on one replica per bucket, and never in a request.
// Nothing waits on them: a missed bucket only keeps the rows until the next one.
func VerificationCodeCleanupJob(queries *db.Queries) JobSpec {
	return JobSpec{
		Name:              JobNameVerificationCodeCleanup,
		Cadence:           time.Hour,
		CatchUpMode:       CatchUpLatestOnly,
		CatchUpWindow:     24 * time.Hour,
		RunTimeout:        10 * time.Minute,
		StaleTimeout:      15 * time.Minute,
		HeartbeatInterval: 30 * time.Second,
		AllowStaleReentry: true,
		MaxAttempts:       3,
		RetryBackoff:      []time.Duration{time.Minute, 5 * time.Minute},
		Scopes:            StaticScopes(ScopeGlobal),
		Handler: makeVerificationCodeCleanupHandler(queries,
			verificationCodeSendCleanupBatchSize, verificationCodeSendCleanupMaxBatches),
	}
}

func makeVerificationCodeCleanupHandler(queries *db.Queries, sendBatchSize int32, sendMaxBatches int) Handler {
	return func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
		// The three tables are independent: one failing must not keep the
		// others from being cleaned.
		var errs []error
		codes, err := queries.DeleteExpiredVerificationCodes(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("delete expired verification codes: %w", err))
		}
		lockouts, err := queries.DeleteExpiredVerificationCodeLockouts(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("delete expired verification code lockouts: %w", err))
		}
		var sends int64
		for batch := 0; batch < sendMaxBatches; batch++ {
			deleted, err := queries.DeleteStaleVerificationCodeSends(ctx, sendBatchSize)
			if err != nil {
				errs = append(errs, fmt.Errorf("delete stale verification code sends: %w", err))
				break
			}
			sends += deleted
			if deleted < int64(sendBatchSize) {
				break
			}
			if in.Heartbeat != nil {
				if err := in.Heartbeat(ctx); err != nil {
					errs = append(errs, err)
					break
				}
			}
		}
		return HandlerResult{
			RowsAffected: codes + lockouts + sends,
			Result:       map[string]any{"codes": codes, "lockouts": lockouts, "sends": sends},
		}, errors.Join(errs...)
	}
}
