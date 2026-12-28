-- name: CreateTaskToken :one
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at, id)
SELECT $1, $2, $3, $4, $5, $6, COALESCE(sqlc.narg('id')::uuid, gen_random_uuid())
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $4 FOR KEY SHARE)
RETURNING *;

-- name: GetTaskTokenByHash :one
-- A token authenticates only while its task is live. Terminal task rows never
-- return to a live status (retries are new rows), so a token whose task is
-- completed, failed or cancelled is dead even when no path deleted it: the
-- bulk failure sweeps (runtime offline, stale tasks, daemon recovery) never
-- delete it, and the per-task deletes are best-effort (GitHub #11378).
-- originator_user_id, accountable_user_id and agent_owner_id are the other
-- people behind the run; authorization caps the token's authority at theirs.
SELECT tt.*, q.originator_user_id, q.accountable_user_id, a.owner_id AS agent_owner_id
FROM task_token tt
JOIN agent_task_queue q ON q.id = tt.task_id
JOIN agent a ON a.id = tt.agent_id
WHERE tt.token_hash = $1
  AND tt.expires_at > now()
  AND q.status NOT IN ('completed', 'failed', 'cancelled');

-- name: DeleteTaskTokensByTask :exec
DELETE FROM task_token WHERE task_id = $1;
