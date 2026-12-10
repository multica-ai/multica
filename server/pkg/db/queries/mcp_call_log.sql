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
SELECT * FROM mcp_call_log
WHERE workspace_id = sqlc.arg(workspace_id)
  AND user_id = sqlc.arg(user_id)
  AND (sqlc.arg(action_kind)::text = '' OR action_kind = sqlc.arg(action_kind))
  AND (
    sqlc.arg(status_filter)::text = ''
    OR (sqlc.arg(status_filter)::text = 'failed' AND status IN ('error', 'denied'))
    OR status = sqlc.arg(status_filter)
  )
  AND (sqlc.arg(client_filter)::text = '' OR client_name = sqlc.arg(client_filter) OR token_name = sqlc.arg(client_filter))
  AND (sqlc.arg(comment_id)::text = '' OR (target_type = 'comment' AND target_id = sqlc.arg(comment_id)))
  AND (
    sqlc.arg(has_cursor)::boolean = FALSE
    OR (created_at, id) < (sqlc.arg(before_at)::timestamptz, sqlc.arg(before_id)::uuid)
  )
ORDER BY created_at DESC, id DESC
LIMIT sqlc.arg(row_limit);

-- name: ListMCPCallLogClientsForUserInWorkspace :many
SELECT DISTINCT COALESCE(NULLIF(token_name, ''), NULLIF(client_name, ''))::text AS label
FROM mcp_call_log
WHERE workspace_id = sqlc.arg(workspace_id)
  AND user_id = sqlc.arg(user_id)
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
