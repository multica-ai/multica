package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// JobNamePruneExecutionHistory is the canonical name used in audit rows.
// Stable across releases — do not rename without a migration.
const JobNamePruneExecutionHistory = "prune_scheduler_execution_history"

const (
	// DefaultExecutionHistoryRetention is how long finished executions are kept
	// when the operator does not choose a window.
	DefaultExecutionHistoryRetention = 30 * 24 * time.Hour

	executionHistoryPruneBatchSize = 5000
	// Caps one run at 1M deleted rows so a backlog drains over several runs.
	executionHistoryPruneMaxDeleted = 1_000_000
)

// ExecutionHistoryPruneJob drops finished sys_cron_executions rows older than
// retention. The table is also the scheduler's cursor, so it keeps the newest
// plan of every (job, scope), every RUNNING lease and every FAILED row with
// attempts left, however old they are.
func ExecutionHistoryPruneJob(pool *pgxpool.Pool, retention time.Duration) JobSpec {
	return JobSpec{
		Name:              JobNamePruneExecutionHistory,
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
		Handler:           makeExecutionHistoryPruneHandler(pool, retention, executionHistoryPruneBatchSize),
	}
}

func makeExecutionHistoryPruneHandler(pool *pgxpool.Pool, retention time.Duration, batchSize int) Handler {
	return func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
		cutoff := in.PlanTime.Add(-retention)
		var total int64
		var cursor executionHistoryCursor
		for total < executionHistoryPruneMaxDeleted {
			deleted, next, err := pruneExecutionHistoryBatch(ctx, pool, cutoff, cursor, batchSize)
			if err != nil {
				return HandlerResult{RowsAffected: total}, err
			}
			total += deleted
			if next == nil {
				break
			}
			cursor = *next
			if in.Heartbeat != nil {
				if err := in.Heartbeat(ctx); err != nil {
					return HandlerResult{RowsAffected: total}, err
				}
			}
		}
		return HandlerResult{
			RowsAffected: total,
			Result:       map[string]any{"cutoff": cutoff.UTC().Format(time.RFC3339)},
		}, nil
	}
}

// executionHistoryCursor is the last row a prune batch examined. The zero
// value sorts before every row.
type executionHistoryCursor struct {
	FinishedAt time.Time
	ID         uuid.UUID
}

// pruneExecutionHistoryBatch examines up to batchSize expired terminal rows
// after the cursor and deletes the ones the scheduler no longer needs. The
// cursor moves past kept rows too, so they are not read again by every batch.
// next is nil when no expired rows are left.
//
// Deleting only rows with a newer plan in the same scope is safe while other
// runners claim plans: the newest plan never qualifies, and a row that does
// qualify is SUCCESS or out of attempts, which tryClaim never reopens.
func pruneExecutionHistoryBatch(
	ctx context.Context,
	pool *pgxpool.Pool,
	cutoff time.Time,
	after executionHistoryCursor,
	batchSize int,
) (deleted int64, next *executionHistoryCursor, err error) {
	var last executionHistoryCursor
	err = pool.QueryRow(ctx, `
		WITH page AS MATERIALIZED (
			SELECT id, job_name, scope_kind, scope_id, plan_time, finished_at,
			       status = 'SUCCESS' OR attempt >= max_attempts AS settled
			  FROM sys_cron_executions
			 WHERE status IN ('SUCCESS', 'FAILED')
			   AND finished_at < $1
			   AND finished_at >= $2
			   AND (finished_at, id) > ($2, $3::uuid)
			 ORDER BY finished_at, id
			 LIMIT $4
		), deleted AS (
			DELETE FROM sys_cron_executions e
			 USING page p
			 WHERE e.id = p.id
			   AND p.settled
			   AND EXISTS (
			       SELECT 1
			         FROM sys_cron_executions newer
			        WHERE newer.job_name   = p.job_name
			          AND newer.scope_kind = p.scope_kind
			          AND newer.scope_id   = p.scope_id
			          AND newer.plan_time  > p.plan_time
			   )
			RETURNING 1
		)
		SELECT (SELECT count(*) FROM deleted), finished_at, id
		  FROM page
		 ORDER BY finished_at DESC, id DESC
		 LIMIT 1
	`, cutoff, after.FinishedAt, after.ID, batchSize).Scan(&deleted, &last.FinishedAt, &last.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, fmt.Errorf("scheduler: prune execution history: %w", err)
	}
	return deleted, &last, nil
}
