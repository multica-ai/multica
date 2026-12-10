-- name: InsertMCPAuditLog :exec
INSERT INTO mcp_audit_log (
    workspace_id,
    user_id,
    auth_type,
    credential_id,
    client_name,
    method,
    target,
    status,
    error_code,
    error_message,
    duration_ms,
    created_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12
);

-- name: ListMCPAuditLogs :many
SELECT
    l.id,
    l.workspace_id,
    l.user_id,
    COALESCE(u.name, '') AS user_name,
    l.auth_type,
    l.credential_id,
    l.client_name,
    l.method,
    l.target,
    l.status,
    l.error_code,
    l.error_message,
    l.duration_ms,
    l.created_at
FROM mcp_audit_log l
LEFT JOIN "user" u ON u.id = l.user_id
WHERE l.workspace_id = sqlc.arg(workspace_id)
  AND l.created_at >= sqlc.arg(since)
  AND (sqlc.narg(user_id)::uuid IS NULL OR l.user_id = sqlc.narg(user_id))
  AND (sqlc.narg(client_name)::text IS NULL OR l.client_name = sqlc.narg(client_name))
  AND (sqlc.narg(status)::text IS NULL OR l.status = sqlc.narg(status))
  AND (
      sqlc.narg(before_created_at)::timestamptz IS NULL
      OR (l.created_at, l.id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid)
  )
ORDER BY l.created_at DESC, l.id DESC
LIMIT sqlc.arg(row_limit);

-- name: CountMCPAuditLogs :one
SELECT COUNT(*)::bigint
FROM mcp_audit_log l
WHERE l.workspace_id = sqlc.arg(workspace_id)
  AND l.created_at >= sqlc.arg(since)
  AND (sqlc.narg(user_id)::uuid IS NULL OR l.user_id = sqlc.narg(user_id))
  AND (sqlc.narg(client_name)::text IS NULL OR l.client_name = sqlc.narg(client_name))
  AND (sqlc.narg(status)::text IS NULL OR l.status = sqlc.narg(status));

-- name: ListMCPAuditLogClients :many
SELECT DISTINCT l.client_name
FROM mcp_audit_log l
WHERE l.workspace_id = sqlc.arg(workspace_id)
  AND l.created_at >= sqlc.arg(since)
  AND (sqlc.narg(user_id)::uuid IS NULL OR l.user_id = sqlc.narg(user_id))
  AND l.client_name <> ''
ORDER BY l.client_name ASC
LIMIT 100;

-- name: PruneOldMCPAuditLogs :execrows
WITH expired AS (
    SELECT m.id
    FROM mcp_audit_log m
    WHERE m.created_at < sqlc.arg(cutoff)
    ORDER BY m.created_at ASC
    LIMIT sqlc.arg(batch_limit)
)
DELETE FROM mcp_audit_log
WHERE mcp_audit_log.id IN (SELECT expired.id FROM expired);
