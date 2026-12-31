-- name: TaskBlockedByProcessCleanup :one
-- A cleanup failure fences this agent on this runtime, including already queued
-- work and future scheduled runs. Only a NEW explicit manual rerun can cross
-- the fence; its successful completion allows later automated work again.
-- Existing failure and result fields are the durable safety markers. A run
-- whose leftover processes the daemon later verified as exited no longer
-- fences (process_cleanup_confirmed). A run its daemon is still checking
-- (process_cleanup_check_until in the future) holds later work instead; see
-- TaskHeldByProcessCleanupCheck. Every other unsafe run fences.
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
          AND (unsafe.failure_reason = 'cleanup_unconfirmed'
            OR (unsafe.status = 'cancelled' AND unsafe.result->>'process_cleanup_pending' = 'true'
                AND unsafe.completed_at <= now() - interval '30 seconds'))
          AND unsafe.result->>'process_cleanup_confirmed' IS DISTINCT FROM 'true'
          AND ((unsafe.result->>'process_cleanup_check_until')::timestamptz > now()) IS NOT TRUE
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

-- name: TaskHeldByProcessCleanupCheck :one
-- An earlier run of this agent on this runtime failed with cleanup_unconfirmed
-- and its daemon is still checking whether the leftover processes exit. Later
-- automatic work waits in the queue until the daemon confirms the exit or the
-- check window ends; then TaskBlockedByProcessCleanup decides as usual. The
-- manual crossing matches TaskBlockedByProcessCleanup. Keep the predicate in
-- sync with the copy in ClaimAgentTask.
SELECT EXISTS (
    SELECT 1
    FROM agent_task_queue candidate
    JOIN agent_task_queue checking
      ON checking.agent_id = candidate.agent_id
     AND checking.runtime_id = candidate.runtime_id
    WHERE candidate.id = @task_id
      AND candidate.status IN ('queued', 'dispatched', 'waiting_local_directory')
      AND checking.failure_reason = 'cleanup_unconfirmed'
      AND checking.status = 'failed'
      AND checking.result->>'process_cleanup_confirmed' IS DISTINCT FROM 'true'
      AND (checking.result->>'process_cleanup_check_until')::timestamptz > now()
      AND NOT EXISTS (
          SELECT 1 FROM agent_task_queue manual
          WHERE manual.agent_id = candidate.agent_id
            AND manual.runtime_id = candidate.runtime_id
            AND manual.rerun_of_task_id IS NOT NULL
            AND manual.retry_of_task_id IS NULL
            AND manual.created_at > checking.completed_at
            AND (manual.id = candidate.id OR manual.status = 'completed')
      )
);

-- name: RequeueTaskForProcessCleanup :one
-- Returns an exact, never-started claim that an earlier run's process cleanup
-- holds (TaskWaitingForProcessCleanup, TaskHeldByProcessCleanupCheck) to the
-- queue. Same agent-first lock order, binding follow-up and dispatched_at CAS
-- as RequeueAgentTaskAfterClaimFailure, but it also takes a task parked for
-- its local directory. Such a task gave up its (issue, agent, thread) pending
-- slot; when a newer task took that slot it is deferred instead, and deferred
-- promotion queues it once the slot frees. A claimed task's channel media is
-- already bound, so its media-pending marker is dropped: left in place it
-- would keep the deferred row in the pending-slot index.
WITH enqueue_agent AS MATERIALIZED (
    SELECT a.id, a.runtime_id FROM agent a
    WHERE a.id = (SELECT agent_id FROM agent_task_queue WHERE id = @task_id)
      AND lock_task_owner_rows(a.id, NULL, NULL)
    FOR KEY SHARE OF a
)
UPDATE agent_task_queue AS task
SET status = CASE WHEN task.status = 'waiting_local_directory' AND EXISTS (
                      SELECT 1 FROM agent_task_queue occupant
                      WHERE occupant.issue_id = task.issue_id
                        AND occupant.agent_id = task.agent_id
                        AND occupant.comment_thread_id IS NOT DISTINCT FROM task.comment_thread_id
                        AND occupant.id <> task.id
                        AND (occupant.status IN ('queued', 'dispatched')
                          OR (occupant.status = 'deferred' AND occupant.context->>'channel_issue_media_pending' = 'true')))
                  THEN 'deferred' ELSE 'queued' END,
    -- Same condition as status: a deferred row is due at once.
    fire_at = CASE WHEN task.status = 'waiting_local_directory' AND EXISTS (
                      SELECT 1 FROM agent_task_queue occupant
                      WHERE occupant.issue_id = task.issue_id
                        AND occupant.agent_id = task.agent_id
                        AND occupant.comment_thread_id IS NOT DISTINCT FROM task.comment_thread_id
                        AND occupant.id <> task.id
                        AND (occupant.status IN ('queued', 'dispatched')
                          OR (occupant.status = 'deferred' AND occupant.context->>'channel_issue_media_pending' = 'true')))
                   THEN now() ELSE task.fire_at END,
    runtime_id = COALESCE(enqueue_agent.runtime_id, task.runtime_id),
    dispatched_at = NULL,
    first_dispatched_at = NULL,
    prepare_lease_expires_at = NULL,
    wait_reason = NULL,
    context = task.context - 'channel_issue_media_pending',
    delivered_comment_ids = '{}'
FROM enqueue_agent
WHERE task.id = @task_id
  AND task.agent_id = enqueue_agent.id
  AND task.runtime_id = @runtime_id
  AND task.status IN ('dispatched', 'waiting_local_directory')
  AND task.started_at IS NULL
  AND task.dispatched_at = @dispatched_at
  AND lock_task_owner_rows(task.agent_id, task.issue_id, COALESCE(enqueue_agent.runtime_id, task.runtime_id))
RETURNING task.*;

-- name: MarkTaskProcessCleanupCheck :exec
-- The daemon that ran this Pi/omp task keeps checking whether the processes
-- it left behind exit, and confirms through ConfirmTaskProcessCleanup. Until
-- then later work of the agent waits instead of failing. The window matches
-- the daemon's (processCleanupWatchWindow) and is measured from this write.
UPDATE agent_task_queue
SET result = result || jsonb_build_object('process_cleanup_check_until', now() + interval '30 minutes')
WHERE id = @id
  AND status = 'failed'
  AND failure_reason = 'cleanup_unconfirmed'
  AND result->>'process_cleanup_capability' = 'pi-process-cleanup-v1'
  AND result->>'process_cleanup_confirmed' IS DISTINCT FROM 'true';

-- name: ConfirmTaskProcessCleanup :execrows
-- The daemon that ran a Pi/omp task later verified that every process the run
-- left behind has exited. The run keeps its terminal status and failure; only
-- its fence lifts. A cancelled run still awaiting its acknowledgement stops
-- holding new work too, and keeps the marker if a late acknowledgement later
-- turns it into a cleanup failure. Replays match no row.
UPDATE agent_task_queue
SET result = (result - 'process_cleanup_pending') || '{"process_cleanup_confirmed":true}'::jsonb
WHERE id = @id
  AND result->>'process_cleanup_capability' = 'pi-process-cleanup-v1'
  AND result->>'process_cleanup_confirmed' IS DISTINCT FROM 'true'
  AND ((status = 'failed' AND failure_reason = 'cleanup_unconfirmed')
    OR (status = 'cancelled' AND result->>'process_cleanup_pending' = 'true'));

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
  AND (sqlc.narg('expected_dispatched_at')::timestamptz IS NULL
       OR dispatched_at = sqlc.narg('expected_dispatched_at')::timestamptz)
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
