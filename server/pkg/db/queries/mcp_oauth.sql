-- name: CreateMCPOAuthClient :one
INSERT INTO mcp_oauth_client (
    client_id,
    client_secret_hash,
    client_name,
    redirect_uris,
    token_endpoint_auth_method,
    client_uri
)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: GetMCPOAuthClient :one
SELECT * FROM mcp_oauth_client
WHERE client_id = $1;

-- name: TouchMCPOAuthClientLastUsed :exec
UPDATE mcp_oauth_client
SET last_used_at = now()
WHERE client_id = $1
  AND (last_used_at IS NULL OR last_used_at < now() - interval '5 minutes');

-- name: CreateMCPOAuthAuthCode :one
INSERT INTO mcp_oauth_auth_code (
    code_hash,
    client_id,
    user_id,
    workspace_id,
  workspace_ids,
  all_workspaces,
    scopes,
    redirect_uri,
    code_challenge,
    resource,
    expires_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING *;

-- name: ConsumeMCPOAuthAuthCode :one
UPDATE mcp_oauth_auth_code
SET consumed_at = now()
WHERE code_hash = $1
  AND consumed_at IS NULL
  AND expires_at > now()
RETURNING *;

-- name: DeleteExpiredMCPOAuthAuthCodes :exec
DELETE FROM mcp_oauth_auth_code
WHERE expires_at < now() - interval '1 hour';

-- name: CreateMCPOAuthGrant :one
INSERT INTO mcp_oauth_grant (
    user_id,
    workspace_id,
  workspace_ids,
  all_workspaces,
    client_id,
    client_name,
    scopes,
    resource
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- name: GetMCPOAuthGrantByID :one
SELECT * FROM mcp_oauth_grant
WHERE id = $1;

-- name: ListActiveMCPOAuthGrantsByUser :many
SELECT
    g.*,
    COALESCE(w.name, '') AS workspace_name,
    COALESCE(w.slug, '') AS workspace_slug
FROM mcp_oauth_grant g
LEFT JOIN workspace w ON w.id = g.workspace_id
WHERE g.user_id = $1
  AND g.revoked_at IS NULL
ORDER BY g.created_at DESC;

-- name: RevokeMCPOAuthGrantByUser :one
UPDATE mcp_oauth_grant
SET revoked_at = now()
WHERE id = $1
  AND user_id = $2
  AND revoked_at IS NULL
RETURNING id;

-- name: RevokeMCPOAuthGrantByID :exec
UPDATE mcp_oauth_grant
SET revoked_at = now()
WHERE id = $1
  AND revoked_at IS NULL;

-- name: TouchMCPOAuthGrantLastUsed :exec
UPDATE mcp_oauth_grant
SET last_used_at = now()
WHERE id = $1
  AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute');

-- name: CreateMCPOAuthToken :one
INSERT INTO mcp_oauth_token (
    grant_id,
    user_id,
    workspace_id,
  workspace_ids,
  all_workspaces,
    token_hash,
    token_prefix,
    token_type,
    expires_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING *;

-- name: GetActiveMCPOAuthAccessTokenByHash :one
SELECT
    t.id AS token_id,
    t.grant_id,
    t.user_id,
    t.workspace_id,
    t.workspace_ids,
    t.all_workspaces,
    t.token_prefix,
    t.expires_at,
    g.client_id,
    g.client_name,
    g.scopes,
    g.resource
FROM mcp_oauth_token t
INNER JOIN mcp_oauth_grant g ON g.id = t.grant_id
WHERE t.token_hash = $1
  AND t.token_type = 'access'
  AND t.revoked_at IS NULL
  AND t.expires_at > now()
  AND g.revoked_at IS NULL;

-- name: GetMCPOAuthTokenByHash :one
SELECT
    t.*,
    g.client_id,
    g.client_name,
    g.scopes,
    g.resource,
    g.revoked_at AS grant_revoked_at
FROM mcp_oauth_token t
INNER JOIN mcp_oauth_grant g ON g.id = t.grant_id
WHERE t.token_hash = $1;

-- name: MarkMCPOAuthRefreshTokenRotated :one
UPDATE mcp_oauth_token
SET rotated_at = now()
WHERE id = $1
  AND token_type = 'refresh'
  AND rotated_at IS NULL
  AND revoked_at IS NULL
  AND expires_at > now()
RETURNING id;

-- name: RevokeMCPOAuthTokensByGrant :exec
UPDATE mcp_oauth_token
SET revoked_at = now()
WHERE grant_id = $1
  AND revoked_at IS NULL;

-- name: RevokeMCPOAuthTokenByHash :one
UPDATE mcp_oauth_token
SET revoked_at = now()
WHERE token_hash = $1
  AND revoked_at IS NULL
RETURNING grant_id, token_type;
