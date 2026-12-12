-- =====================
-- Native Lark/Feishu CLI app connections (MUL-11014)
-- =====================

-- name: UpsertLarkAppCredentials :one
-- Step 1 (PersonalAgent QR or manual self-built app): stores the sealed
-- app_id/app_secret and keeps any existing active tokens only when the same
-- app_id and brand are reused; changing the app resets tokens and marks
-- status pending_auth until the user authorizes via Device Flow.
INSERT INTO lark_app_connection (
    app_slug, scope, owner_id, workspace_id, connected_by,
    brand, app_id, app_secret, open_id, status
) VALUES (
    $1, $2, $3, $4, $5,
    $6, $7, $8, $9, 'pending_auth'
)
ON CONFLICT (scope, owner_id, app_slug, workspace_id) DO UPDATE SET
    connected_by     = EXCLUDED.connected_by,
    brand            = EXCLUDED.brand,
    app_id           = EXCLUDED.app_id,
    app_secret       = EXCLUDED.app_secret,
    open_id          = CASE WHEN EXCLUDED.open_id <> '' THEN EXCLUDED.open_id ELSE lark_app_connection.open_id END,
    access_token     = CASE WHEN lark_app_connection.app_id = EXCLUDED.app_id AND lark_app_connection.brand = EXCLUDED.brand THEN lark_app_connection.access_token ELSE NULL END,
    refresh_token    = CASE WHEN lark_app_connection.app_id = EXCLUDED.app_id AND lark_app_connection.brand = EXCLUDED.brand THEN lark_app_connection.refresh_token ELSE NULL END,
    expires_at       = CASE WHEN lark_app_connection.app_id = EXCLUDED.app_id AND lark_app_connection.brand = EXCLUDED.brand THEN lark_app_connection.expires_at ELSE NULL END,
    refresh_expires_at = CASE WHEN lark_app_connection.app_id = EXCLUDED.app_id AND lark_app_connection.brand = EXCLUDED.brand THEN lark_app_connection.refresh_expires_at ELSE NULL END,
    granted_scopes   = CASE WHEN lark_app_connection.app_id = EXCLUDED.app_id AND lark_app_connection.brand = EXCLUDED.brand THEN lark_app_connection.granted_scopes ELSE '' END,
    status           = CASE WHEN lark_app_connection.app_id = EXCLUDED.app_id AND lark_app_connection.brand = EXCLUDED.brand AND lark_app_connection.status = 'active' THEN 'active' ELSE 'pending_auth' END,
    updated_at       = now()
RETURNING *;

-- name: ActivateLarkAppConnection :one
UPDATE lark_app_connection
SET access_token       = $2,
    refresh_token      = $3,
    expires_at         = $4,
    refresh_expires_at = $5,
    granted_scopes     = $6,
    account_name       = CASE WHEN sqlc.arg('account_name')::text <> '' THEN sqlc.arg('account_name')::text ELSE account_name END,
    open_id            = CASE WHEN sqlc.arg('open_id')::text <> '' THEN sqlc.arg('open_id')::text ELSE open_id END,
    status             = 'active',
    connected_at       = now(),
    updated_at         = now()
WHERE id = $1
RETURNING *;

-- name: GetLarkAppConnectionForScope :one
SELECT * FROM lark_app_connection
WHERE app_slug = $1 AND scope = $2 AND owner_id = $3 AND workspace_id = $4
LIMIT 1;

-- name: GetActiveLarkAppConnection :one
SELECT * FROM lark_app_connection
WHERE app_slug = $1 AND scope = $2 AND owner_id = $3 AND workspace_id = $4 AND status = 'active'
LIMIT 1;

-- name: ListLarkAppConnectionsForOwner :many
SELECT * FROM lark_app_connection
WHERE scope = $1 AND owner_id = $2 AND workspace_id = $3 AND status IN ('active', 'expired')
ORDER BY connected_at DESC;

-- name: GetLarkAppConnectionForOwner :one
SELECT * FROM lark_app_connection
WHERE id = $1 AND scope = $2 AND owner_id = $3;

-- name: GetLarkAppConnection :one
SELECT * FROM lark_app_connection
WHERE id = $1;

-- name: LockLarkAppConnection :one
-- Serializes UAT refresh: Lark refresh tokens rotate on use.
SELECT * FROM lark_app_connection
WHERE id = $1
FOR UPDATE;

-- name: UpdateLarkAppConnectionTokens :exec
UPDATE lark_app_connection
SET access_token       = $2,
    refresh_token      = $3,
    expires_at         = $4,
    refresh_expires_at = $5,
    updated_at         = now()
WHERE id = $1;

-- name: SetLarkAppConnectionStatus :exec
-- Expired drops tokens (keeps app_id/app_secret so reconnect skips app creation);
-- revoked drops all secrets including app_secret.
UPDATE lark_app_connection
SET status             = $2,
    app_secret         = CASE WHEN $2::text = 'revoked' THEN NULL ELSE app_secret END,
    access_token       = CASE WHEN $2::text = 'active' THEN access_token ELSE NULL END,
    refresh_token      = CASE WHEN $2::text = 'active' THEN refresh_token ELSE NULL END,
    expires_at         = CASE WHEN $2::text = 'active' THEN expires_at ELSE NULL END,
    refresh_expires_at = CASE WHEN $2::text = 'active' THEN refresh_expires_at ELSE NULL END,
    updated_at         = now()
WHERE id = $1;

-- name: TouchLarkAppConnection :exec
UPDATE lark_app_connection
SET last_used_at = now()
WHERE id = $1;
