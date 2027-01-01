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

-- name: RecoverAgentsAPILeaderToken :execrows
-- Retain the original grant and expiry, and fence workspace deletion.
INSERT INTO task_token (token_hash, task_id, agent_id, workspace_id, user_id, expires_at)
SELECT sqlc.arg(token_hash)::text, t.id, t.agent_id, rt.workspace_id, rt.owner_id, tt.expires_at
FROM agent_task_queue t
JOIN agent_runtime rt ON rt.id = t.runtime_id
JOIN squad s ON s.id = t.squad_id AND s.workspace_id = rt.workspace_id
    AND s.leader_id = t.agent_id AND s.archived_at IS NULL
JOIN cloud_agent_connection cc ON cc.workspace_id = rt.workspace_id AND cc.provider = rt.provider
    AND cc.enabled AND cc.owner_id = rt.owner_id AND cc.revision = sqlc.arg(revision)
JOIN task_token tt ON tt.task_id = t.id AND tt.agent_id = t.agent_id
    AND tt.workspace_id = rt.workspace_id AND tt.user_id = rt.owner_id
WHERE rt.workspace_id = sqlc.arg(workspace_id) AND rt.id = sqlc.arg(runtime_id)
    AND t.id = sqlc.arg(task_id) AND t.issue_id = sqlc.arg(issue_id)
    AND rt.daemon_id = sqlc.arg(daemon_id) AND rt.provider = 'agents_api'
    AND t.is_leader_task AND t.status = 'running' AND tt.expires_at > now()
    AND EXISTS (SELECT 1 FROM workspace WHERE workspace.id = rt.workspace_id FOR KEY SHARE)
ORDER BY tt.expires_at
LIMIT 1;
