package scheduler

import (
	"context"
	"fmt"
	"time"

	"github.com/multica-ai/multica/server/internal/securityaudit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// JobNamePruneSecurityAudit is the canonical scheduler job name for security
// audit retention.
const JobNamePruneSecurityAudit = "prune_security_audit_events"

const (
	securityAuditPruneBatchSize  = 5000
	securityAuditPruneMaxBatches = 200
)

// SecurityAuditPruneJob deletes security_audit_event rows older than the
// retention policy stored in the database (security_audit_policy), through
// the table owner's maintenance function.
func SecurityAuditPruneJob(q *db.Queries) JobSpec {
	return JobSpec{
		Name:              JobNamePruneSecurityAudit,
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
		Handler: func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
			var total int64
			for batch := 0; batch < securityAuditPruneMaxBatches; batch++ {
				deleted, err := securityaudit.PruneBatch(ctx, q, securityAuditPruneBatchSize)
				if err != nil {
					return HandlerResult{RowsAffected: total}, fmt.Errorf("prune security audit events: %w", err)
				}
				total += deleted
				if deleted < securityAuditPruneBatchSize {
					break
				}
				if in.Heartbeat != nil {
					if err := in.Heartbeat(ctx); err != nil {
						return HandlerResult{RowsAffected: total}, err
					}
				}
			}
			return HandlerResult{RowsAffected: total}, nil
		},
	}
}
