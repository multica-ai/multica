-- name: EnsureAutopilotQuotaPeriod :one
-- The no-op update is intentional: ON CONFLICT UPDATE locks the period row for
-- the caller's transaction, serialising admission for one workspace/period.
INSERT INTO autopilot_quota_period (workspace_id, period_start, period_end)
VALUES ($1, $2, $3)
ON CONFLICT (workspace_id, period_start, period_end) DO UPDATE
SET updated_at = autopilot_quota_period.updated_at
RETURNING *;

-- name: GetAutopilotQuotaPeriod :one
SELECT * FROM autopilot_quota_period
WHERE workspace_id = $1 AND period_start = $2 AND period_end = $3;

-- name: GetAutopilotQuotaReservationByKey :one
SELECT * FROM autopilot_quota_reservation
WHERE workspace_id = $1
  AND period_start = $2
  AND period_end = $3
  AND idempotency_key = $4
  AND state <> 'released';

-- name: CreateAutopilotQuotaReservation :one
INSERT INTO autopilot_quota_reservation (
    workspace_id, period_start, period_end, policy_revision,
    subscription_version, source, idempotency_key
) VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- name: IncrementAutopilotQuotaReserved :one
UPDATE autopilot_quota_period
SET reserved_count = reserved_count + 1,
    updated_at = now()
WHERE workspace_id = $1 AND period_start = $2 AND period_end = $3
RETURNING *;

-- name: IncrementAutopilotQuotaBlocked :one
UPDATE autopilot_quota_period
SET blocked_counts = jsonb_set(
        blocked_counts,
        ARRAY[@source::text],
        to_jsonb(COALESCE((blocked_counts ->> @source::text)::bigint, 0) + 1),
        true
    ),
    updated_at = now()
WHERE workspace_id = @workspace_id
  AND period_start = @period_start
  AND period_end = @period_end
RETURNING *;

-- name: MarkAutopilotQuotaRejectionNotified :one
-- rejection_notified_limit records the limit the notice was sent at, so a
-- per-limit notification policy can notify again after the limit changes.
UPDATE autopilot_quota_period
SET rejection_notified_at = now(),
	rejection_notified_limit = sqlc.narg('notified_limit')::bigint,
	updated_at = now()
WHERE workspace_id = @workspace_id
	AND period_start = @period_start
	AND period_end = @period_end
RETURNING *;

-- name: ConsumeAutopilotQuotaReservation :one
-- used_count is monotonic within a period: consuming a reserved slot is the
-- only write that changes it, and no release path decrements it.
WITH locked AS (
    SELECT qr.* FROM autopilot_quota_reservation qr
    WHERE qr.id = @reservation_id AND qr.state = 'reserved'
    FOR UPDATE
), changed AS (
    UPDATE autopilot_quota_reservation AS r
    SET state = 'consumed', finalized_at = now()
    FROM locked
    WHERE r.id = locked.id
      AND EXISTS (
          SELECT 1 FROM autopilot_quota_period p
          WHERE p.workspace_id = locked.workspace_id
            AND p.period_start = locked.period_start
            AND p.period_end = locked.period_end
      )
    RETURNING locked.workspace_id, locked.period_start, locked.period_end
)
UPDATE autopilot_quota_period AS p
SET reserved_count = reserved_count - 1,
    used_count = used_count + 1,
    updated_at = now()
FROM changed
WHERE p.workspace_id = changed.workspace_id
  AND p.period_start = changed.period_start
  AND p.period_end = changed.period_end
RETURNING p.*;

-- name: ReleaseAutopilotQuotaReservation :one
-- Release is intentionally limited to still-reserved work. A consumed
-- create_issue slot remains counted after cancellation, blocking, or deletion.
WITH locked AS (
    SELECT qr.* FROM autopilot_quota_reservation qr
    WHERE qr.id = @reservation_id AND qr.state = 'reserved'
    FOR UPDATE
), changed AS (
    UPDATE autopilot_quota_reservation AS r
    SET state = 'released', finalized_at = now()
    FROM locked
    WHERE r.id = locked.id
      AND EXISTS (
          SELECT 1 FROM autopilot_quota_period p
          WHERE p.workspace_id = locked.workspace_id
            AND p.period_start = locked.period_start
            AND p.period_end = locked.period_end
      )
    RETURNING locked.workspace_id, locked.period_start, locked.period_end
)
UPDATE autopilot_quota_period AS p
SET reserved_count = reserved_count - 1,
    updated_at = now()
FROM changed
WHERE p.workspace_id = changed.workspace_id
  AND p.period_start = changed.period_start
  AND p.period_end = changed.period_end
RETURNING p.*;

-- name: ListRecoverableAutopilotQuotaReservations :many
-- Runs every minute, so its cost must follow the reserved rows, not the run and
-- task history. The two LIMIT 1 subqueries look up one row per reservation by
-- index. Without the LIMIT the planner may hash instead, reading all of
-- autopilot_run (the join) or agent_task_queue (as NOT EXISTS). At most one run
-- has a given quota_reservation_id, so the LIMIT drops nothing.
SELECT r.*
FROM autopilot_quota_reservation r
LEFT JOIN LATERAL (
    SELECT run.id, run.status, run.source, run.issue_id, run.task_id
    FROM autopilot_run run
    WHERE run.quota_reservation_id = r.id
    LIMIT 1
) ar ON true
WHERE r.state = 'reserved'
  AND (
      (
          r.created_at < @terminal_created_before
          AND (ar.id IS NULL OR ar.status IN ('completed', 'failed', 'skipped'))
      )
      OR (
          -- Task-backed runs (run_only / chat_turn) whose linked task already
          -- reached a terminal state past the grace window while the run row
          -- stayed non-terminal (e.g. a missed sync or pre-fix bulk cancel).
          -- create_issue runs (issue_id IS NOT NULL) are excluded because
          -- their quota is consumed at issue creation, not task completion.
          -- Unlaunched schedule/webhook runs (no task yet) stay untouched.
          ar.id IS NOT NULL
          AND ar.issue_id IS NULL
          AND ar.status NOT IN ('completed', 'failed', 'skipped')
          AND (
              (
                  ar.task_id IS NOT NULL
                  AND EXISTS (
                      SELECT 1
                      FROM agent_task_queue task
                      WHERE task.id = ar.task_id
                        AND task.status IN ('completed', 'failed', 'cancelled')
                        AND COALESCE(task.completed_at, r.created_at) < @terminal_created_before
                  )
              )
              OR (
                  ar.task_id IS NULL
                  AND EXISTS (
                      SELECT 1
                      FROM agent_task_queue task
                      WHERE task.autopilot_run_id = ar.id
                        AND task.status IN ('completed', 'failed', 'cancelled')
                        AND COALESCE(task.completed_at, r.created_at) < @terminal_created_before
                  )
              )
          )
          AND NOT EXISTS (
              SELECT 1
              FROM agent_task_queue other
              WHERE other.autopilot_run_id = ar.id
                AND (
                    other.status NOT IN ('completed', 'failed', 'cancelled')
                    OR COALESCE(other.completed_at, r.created_at) >= @terminal_created_before
                )
          )
      )
      OR (
          -- Manual/API requests have no durable retry owner. Reclaim only an
          -- hours-old partial run with neither a linked side effect nor even
          -- an unlinked task row; schedule and webhook retries repair their
          -- own partial state and are deliberately excluded.
          r.created_at < @partial_created_before
          AND ar.source IN ('manual', 'api')
          AND (
              ar.status = 'pending'
              OR (ar.status = 'issue_created' AND ar.issue_id IS NULL)
              OR (ar.status = 'running' AND ar.task_id IS NULL)
          )
          AND (
              SELECT task.id
              FROM agent_task_queue task
              WHERE task.autopilot_run_id = ar.id
              LIMIT 1
          ) IS NULL
      )
  )
ORDER BY r.created_at
LIMIT @row_limit;
