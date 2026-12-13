-- name: TaskBlockedByProcessCleanup :one
-- A cleanup failure fences this agent on this runtime, including already queued
-- work and future scheduled runs. Exclude only individually verified exits
-- before selecting the latest remaining fence. Manual recovery still applies.
SELECT EXISTS (
    SELECT 1
    FROM agent_task_queue candidate
    JOIN LATERAL (
        SELECT CASE WHEN unsafe.status = 'cancelled'
                    AND unsafe.result->>'process_cleanup_pending' = 'true'
               THEN unsafe.completed_at + interval '30 seconds'
               ELSE COALESCE(unsafe.completed_at, unsafe.created_at)
               END AS completed_at
        FROM agent_task_queue unsafe
        WHERE unsafe.agent_id = candidate.agent_id
          AND unsafe.runtime_id = candidate.runtime_id
          AND ((unsafe.failure_reason = 'cleanup_unconfirmed'
                AND (unsafe.status = 'failed'
                     AND unsafe.result->>'process_cleanup_capability' = 'pi-process-cleanup-v1'
                     AND unsafe.result->>'pi_recheck_provider' IN ('pi', 'omp')
                     AND unsafe.result->'pi_cleanup_confirmed' = 'true'::jsonb) IS NOT TRUE)
            OR (unsafe.status = 'cancelled' AND unsafe.result->>'process_cleanup_pending' = 'true'
                AND unsafe.completed_at <= now() - interval '30 seconds'))
        ORDER BY unsafe.completed_at DESC, unsafe.id DESC
        LIMIT 1
    ) unsafe ON true
    WHERE candidate.id = @task_id
      AND candidate.status IN ('queued', 'dispatched', 'waiting_local_directory')
      AND NOT EXISTS (
          SELECT 1 FROM agent_task_queue manual
          WHERE manual.agent_id = candidate.agent_id
            AND manual.runtime_id = candidate.runtime_id
            AND manual.rerun_of_task_id IS NOT NULL
            AND manual.retry_of_task_id IS NULL
            AND manual.created_at > unsafe.completed_at
            AND (manual.id = candidate.id OR manual.status = 'completed')
      )
);

-- name: ConfirmPiTaskProcessCleanup :exec
-- Bind both claims to the same agent and runtime. A stale confirmation can
-- never release a different failure or change the original terminal outcome.
UPDATE agent_task_queue prior
SET result = prior.result || '{"pi_cleanup_confirmed":true}'::jsonb
FROM agent_task_queue candidate
JOIN agent_runtime runtime ON runtime.id = candidate.runtime_id
WHERE candidate.id = @candidate_id
  AND candidate.runtime_id = @runtime_id
  AND candidate.dispatched_at = @candidate_dispatched_at
  AND candidate.status IN ('dispatched', 'waiting_local_directory')
  AND runtime.provider IN ('pi', 'omp') AND runtime.provider = @provider
  AND prior.id = @task_id AND prior.dispatched_at = @dispatched_at
  AND prior.runtime_id = candidate.runtime_id AND prior.agent_id = candidate.agent_id
  AND prior.status = 'failed' AND prior.failure_reason = 'cleanup_unconfirmed'
  AND prior.started_at IS NOT NULL
  AND prior.result->>'pi_recheck_provider' = runtime.provider
  AND prior.result->>'process_cleanup_capability' = 'pi-process-cleanup-v1'
  AND prior.result->'pi_cleanup_confirmed' IS DISTINCT FROM 'true'::jsonb;

-- name: FailCancelledTaskProcessCleanup :one
-- The daemon's cancellation acknowledgement can discover that local work did
-- NOT stop. Preserve the cancelled run's metadata but surface this as failure.
-- The status CAS makes replay harmless and leaves completed/failed rows alone.
UPDATE agent_task_queue
SET status = 'failed',
    error = concat_ws('; ', NULLIF(error, ''), @error_message::text),
    failure_reason = 'cleanup_unconfirmed',
    completed_at = now(),
    chat_finalize_deferred_at = NULL
WHERE id = @id AND status = 'cancelled'
RETURNING *;

-- name: MarkPiTaskProcessCleanupPending :exec
-- Cancellation makes the task terminal before the daemon finishes stopping it.
-- Only a run that negotiated confirmation at start holds a fence until ack.
UPDATE agent_task_queue task
SET result = COALESCE(task.result, '{}'::jsonb) || '{"process_cleanup_pending":true}'::jsonb
WHERE task.id = @id AND task.status = 'cancelled' AND task.started_at IS NOT NULL
  AND EXISTS (
      SELECT 1 FROM agent_runtime runtime
      WHERE runtime.id = task.runtime_id
        AND ((runtime.provider IN ('pi', 'omp') AND task.result->>'process_cleanup_capability' = 'pi-process-cleanup-v1')
          OR (runtime.provider = 'museapp' AND task.result->>'process_cleanup_capability' = 'museapp-process-cleanup-v1'))
  );

-- name: ClearTaskProcessCleanupPending :exec
UPDATE agent_task_queue
SET result = result - 'process_cleanup_pending'
WHERE id = @id AND status IN ('cancelled', 'failed')
  AND result->>'process_cleanup_pending' = 'true';

-- name: MarkMuseAppRecoveryCleanupUnconfirmed :many
-- Run inside the bulk terminal-write transaction, before its rows reach the
-- retry pipeline. Losing a daemon cannot stop an independently running worker.
-- Keep the start-time capability as evidence if the runtime was later changed
-- or removed; legacy Muse daemons are recognized by their runtime provider.
UPDATE agent_task_queue task
SET failure_reason = 'cleanup_unconfirmed',
    error = concat_ws('; ', NULLIF(task.error, ''),
        'Muse worker may still be running after daemon recovery or loss of contact. Check and stop it before manually rerunning.')
WHERE task.id = ANY(@task_ids::uuid[])
  AND task.status = 'failed' AND task.started_at IS NOT NULL
  AND task.failure_reason IN ('runtime_recovery', 'runtime_offline', 'timeout')
  AND (task.result->>'process_cleanup_capability' = 'museapp-process-cleanup-v1'
    OR EXISTS (SELECT 1 FROM agent_runtime runtime
               WHERE runtime.id = task.runtime_id AND runtime.provider = 'museapp'))
RETURNING task.*;

-- name: TaskWaitingForProcessCleanup :one
SELECT EXISTS (
    SELECT 1 FROM agent_task_queue candidate
    JOIN agent_task_queue stopping ON stopping.agent_id = candidate.agent_id AND stopping.runtime_id = candidate.runtime_id
    WHERE candidate.id = @id AND candidate.status IN ('dispatched', 'waiting_local_directory')
      AND stopping.status = 'cancelled' AND stopping.result->>'process_cleanup_pending' = 'true'
      AND stopping.completed_at > now() - interval '30 seconds'
);
