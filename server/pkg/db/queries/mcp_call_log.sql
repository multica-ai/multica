-- name: InsertMCPCallLog :one
INSERT INTO mcp_call_log (
    id, workspace_id, user_id, auth_type, token_id, grant_id,
    token_name, token_prefix, client_name, tool_name, action_kind,
    status, error_message, duration_ms, target_type, target_id,
    issue_id, issue_identifier, summary, idempotency_key
) VALUES (
    sqlc.arg(id),
    sqlc.narg(workspace_id),
    sqlc.arg(user_id),
    sqlc.arg(auth_type),
    sqlc.narg(token_id),
    sqlc.narg(grant_id),
    sqlc.arg(token_name),
    sqlc.arg(token_prefix),
    sqlc.arg(client_name),
    sqlc.arg(tool_name),
    sqlc.arg(action_kind),
    sqlc.arg(status),
    sqlc.arg(error_message),
    sqlc.arg(duration_ms),
    sqlc.arg(target_type),
    sqlc.arg(target_id),
    sqlc.narg(issue_id),
    sqlc.arg(issue_identifier),
    sqlc.arg(summary),
    sqlc.arg(idempotency_key)
)
RETURNING *;

-- name: ListMCPCallLogsForUserInWorkspace :many
SELECT
    l.id,
    l.workspace_id,
    l.user_id,
    COALESCE(u.name, '')::text AS user_name,
    l.auth_type,
    l.token_id,
    l.grant_id,
    l.token_name,
    l.token_prefix,
    l.client_name,
    l.tool_name,
    l.action_kind,
    l.status,
    l.error_message,
    l.duration_ms,
    l.target_type,
    l.target_id,
    l.issue_id,
    l.issue_identifier,
    l.summary,
    l.idempotency_key,
    l.created_at
FROM mcp_call_log l
LEFT JOIN "user" u ON u.id = l.user_id
WHERE l.workspace_id = sqlc.arg(workspace_id)
  AND (sqlc.narg(user_id)::uuid IS NULL OR l.user_id = sqlc.narg(user_id)::uuid)
  AND (sqlc.arg(action_kind)::text = '' OR l.action_kind = sqlc.arg(action_kind))
  AND (
    sqlc.arg(status_filter)::text = ''
    OR (sqlc.arg(status_filter)::text = 'failed' AND l.status IN ('error', 'denied'))
    OR l.status = sqlc.arg(status_filter)
  )
  AND (sqlc.arg(client_filter)::text = '' OR l.client_name = sqlc.arg(client_filter) OR l.token_name = sqlc.arg(client_filter))
  AND (sqlc.arg(comment_id)::text = '' OR (l.target_type = 'comment' AND l.target_id = sqlc.arg(comment_id)))
  AND (
    sqlc.arg(has_cursor)::boolean = FALSE
    OR (l.created_at, l.id) < (sqlc.arg(before_at)::timestamptz, sqlc.arg(before_id)::uuid)
  )
ORDER BY l.created_at DESC, l.id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListMCPCallLogClientsForUserInWorkspace :many
SELECT DISTINCT COALESCE(NULLIF(token_name, ''), NULLIF(client_name, ''))::text AS label
FROM mcp_call_log
WHERE workspace_id = sqlc.arg(workspace_id)
  AND (sqlc.narg(user_id)::uuid IS NULL OR user_id = sqlc.narg(user_id)::uuid)
  AND COALESCE(NULLIF(token_name, ''), NULLIF(client_name, '')) IS NOT NULL
ORDER BY label ASC
LIMIT 50;

-- name: PruneMCPCallLogs :execrows
WITH doomed AS (
    SELECT id FROM mcp_call_log
    WHERE created_at < sqlc.arg(cutoff)::timestamptz
    ORDER BY created_at ASC
    LIMIT sqlc.arg(batch_size)
)
DELETE FROM mcp_call_log
WHERE id IN (SELECT id FROM doomed);
