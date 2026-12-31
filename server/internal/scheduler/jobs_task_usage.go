package scheduler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/taskusagebackfill"
)

// JobNameRollupTaskUsageHourly is the canonical name used in audit
// rows. Stable across releases — do not rename without a migration.
const JobNameRollupTaskUsageHourly = "rollup_task_usage_hourly"

// taskUsageDrainBudget bounds how long one run keeps starting queue-drain
// batches after its tick. Each batch is its own short transaction, so stopping
// leaves nothing half done; the rest of the queue waits for the next run. The
// budget leaves the last batch room to finish inside RunTimeout.
//
// The budget counts the tick as well. A run whose tick spends all of it still
// moves the queue: every batch, the tick's included, gives half its hours to
// the queued hours that have waited longest (MUL-11714).
const taskUsageDrainBudget = 2 * time.Minute

// TaskUsageHourlyJob returns the JobSpec that drives the
// task_usage_hourly rollup. The handler calls the existing
// `rollup_task_usage_hourly()` SQL function, which already holds
// advisory lock 4246 internally so a concurrent legacy pg_cron tick or
// manual call is safe (RFC §11.3).
//
// The spec is the canonical settings from the RFC §11.1, except that
// run_timeout dropped from 25m to 5m once every rollup transaction became
// bounded (MUL-11591):
//
//	cadence:               5m
//	schedule_delay:        5m
//	catch_up_mode:         latest_only (handler watermark drives history)
//	run_timeout:           5m
//	stale_timeout:         30m
//	heartbeat_interval:    30s
//	max_attempts:          3
//	retry_backoff:         1m, 5m, 15m
//	allow_stale_reentry:   true
func TaskUsageHourlyJob(pool *pgxpool.Pool) JobSpec {
	return JobSpec{
		Name:              JobNameRollupTaskUsageHourly,
		Cadence:           5 * time.Minute,
		ScheduleDelay:     5 * time.Minute,
		CatchUpMode:       CatchUpLatestOnly,
		CatchUpWindow:     24 * time.Hour,
		RunTimeout:        5 * time.Minute,
		StaleTimeout:      30 * time.Minute,
		HeartbeatInterval: 30 * time.Second,
		AllowStaleReentry: true,
		MaxAttempts:       3,
		RetryBackoff: []time.Duration{
			1 * time.Minute,
			5 * time.Minute,
			15 * time.Minute,
		},
		Scopes:  StaticScopes(ScopeGlobal),
		Handler: makeTaskUsageHourlyHandler(pool),
	}
}

// makeTaskUsageHourlyHandler runs one rollup tick, then drains the dirty-hour
// queue, and reads the watermark before/after so the audit row records whether
// business state advanced, plus the queue backlog the run left behind.
//
// The tick (`rollup_task_usage_hourly()`) advances the watermark and
// recomputes at most a fixed number of hours; the rest stays on
// task_usage_hourly_dirty. `rollup_task_usage_hourly_drain()` then works the
// queue off in equally bounded batches, each in its own transaction, so a
// large backlog (an issue with a long usage history moved to another project,
// say) commits as it goes instead of holding one transaction, and the
// writer's xmin horizon, until it finishes or RunTimeout rolls all of it back
// (MUL-11591).
//
// Both functions take advisory lock 4246 inside SQL. A tick that loses it
// returns 0 and a drain that loses it returns NULL; either way another writer
// is doing the same work, so this attempt completes as SUCCESS.
func makeTaskUsageHourlyHandler(pool *pgxpool.Pool) Handler {
	return func(ctx context.Context, in HandlerInput) (HandlerResult, error) {
		watermarkBefore, err := readTaskUsageWatermark(ctx, pool)
		if err != nil {
			return HandlerResult{}, fmt.Errorf("read watermark before: %w", err)
		}

		start := time.Now()
		var rows int64
		if err := pool.QueryRow(ctx, `SELECT rollup_task_usage_hourly()`).Scan(&rows); err != nil {
			return HandlerResult{}, fmt.Errorf("rollup_task_usage_hourly: %w", err)
		}

		// A NULL drain result means nothing is queued before the watermark, or
		// another writer holds 4246.
		drainBatches := 0
		for time.Since(start) < taskUsageDrainBudget {
			var drained *int64
			if err := pool.QueryRow(ctx, `SELECT rollup_task_usage_hourly_drain()`).Scan(&drained); err != nil {
				return HandlerResult{}, fmt.Errorf("rollup_task_usage_hourly_drain (batch %d): %w", drainBatches+1, err)
			}
			if drained == nil {
				break
			}
			drainBatches++
			rows += *drained
		}

		watermarkAfter, err := readTaskUsageWatermark(ctx, pool)
		if err != nil {
			return HandlerResult{}, fmt.Errorf("read watermark after: %w", err)
		}

		// What the run left on the queue. Queue rows are no longer pruned by
		// age (MUL-11713), so a backlog that is not draining shows up here as
		// a growing hour count and an old oldest row.
		var queueHours int64
		var queueOldest *time.Time
		if err := pool.QueryRow(ctx, `
			SELECT COUNT(DISTINCT bucket_hour), MIN(enqueued_at)
			  FROM task_usage_hourly_dirty
		`).Scan(&queueHours, &queueOldest); err != nil {
			return HandlerResult{}, fmt.Errorf("read queue backlog: %w", err)
		}

		// Light heartbeat at the end keeps stale_after fresh for jobs
		// that ran much shorter than HeartbeatInterval.
		if in.Heartbeat != nil {
			_ = in.Heartbeat(ctx)
		}

		result := map[string]any{
			"advisory_lock_id": taskusagebackfill.AdvisoryLockKey,
			"drain_batches":    drainBatches,
			"queue_hours":      queueHours,
		}
		if queueOldest != nil {
			result["queue_oldest_enqueued_at"] = queueOldest.UTC().Format(time.RFC3339)
		}
		if !watermarkBefore.IsZero() {
			result["watermark_before"] = watermarkBefore.UTC().Format(time.RFC3339)
		}
		if !watermarkAfter.IsZero() {
			result["watermark_after"] = watermarkAfter.UTC().Format(time.RFC3339)
		}
		return HandlerResult{
			RowsAffected: rows,
			Result:       result,
		}, nil
	}
}

// readTaskUsageWatermark reads the current watermark; returns zero
// time.Time if the row is missing (shouldn't happen post-101, but the
// handler should not panic in that case).
func readTaskUsageWatermark(ctx context.Context, pool *pgxpool.Pool) (time.Time, error) {
	var t time.Time
	err := pool.QueryRow(ctx, `
		SELECT watermark_at
		  FROM task_usage_hourly_rollup_state
		 WHERE id = 1
	`).Scan(&t)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	return t, nil
}
