-- name: LockAgentsAPIIssueTaskForStop :one
-- Serialize the stop request with /start and terminal reports on the same task.
SELECT task.*
FROM agent_task_queue task
JOIN agent_runtime runtime ON runtime.id = task.runtime_id
WHERE task.id = $1
  AND task.issue_id IS NOT NULL AND task.chat_session_id IS NULL
  AND runtime.provider = 'agents_api'
FOR UPDATE OF task;

-- name: RequestAgentsAPIIssueTaskStop :one
UPDATE agent_task_queue
SET result = COALESCE(result, '{}'::jsonb) || '{"agents_api_stop":"stopping"}'::jsonb,
    cancelled_by_type = sqlc.arg('cancelled_by_type'),
    cancelled_by_id = sqlc.narg('cancelled_by_id'),
    cancelled_by_name = sqlc.narg('cancelled_by_name')
WHERE id = $1 AND status = 'running' AND result->>'agents_api_stop' IS NULL
RETURNING *;

-- name: RecordAgentsAPIIssueTaskStop :one
UPDATE agent_task_queue
SET result = result || jsonb_build_object('agents_api_stop', sqlc.arg('stop_state')::text),
    session_id = COALESCE(session_id, sqlc.narg('session_id'))
WHERE id = $1 AND status = 'running'
  AND result->>'agents_api_stop' IN ('stopping', 'unconfirmed')
RETURNING *;
