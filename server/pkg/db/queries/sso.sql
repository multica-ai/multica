-- name: GetSSOProvider :one
SELECT * FROM instance_sso_provider WHERE id = 'default';

-- name: UpsertSSOProvider :one
-- A NULL secret keeps the stored one, so an admin can change other fields
-- without re-entering it.
INSERT INTO instance_sso_provider (
    id, enabled, display_name, issuer_url, client_id, client_secret_encrypted,
    scopes, oidc_only, updated_by, updated_at
) VALUES (
    'default', sqlc.arg(enabled), sqlc.arg(display_name), sqlc.arg(issuer_url),
    sqlc.arg(client_id), sqlc.narg(client_secret_encrypted), sqlc.arg(scopes),
    sqlc.arg(oidc_only), sqlc.arg(updated_by), now()
)
ON CONFLICT (id) DO UPDATE SET
    enabled = EXCLUDED.enabled,
    display_name = EXCLUDED.display_name,
    issuer_url = EXCLUDED.issuer_url,
    client_id = EXCLUDED.client_id,
    client_secret_encrypted = COALESCE(EXCLUDED.client_secret_encrypted, instance_sso_provider.client_secret_encrypted),
    scopes = EXCLUDED.scopes,
    oidc_only = EXCLUDED.oidc_only,
    updated_by = EXCLUDED.updated_by,
    updated_at = now()
RETURNING *;

-- name: GetUserIdentity :one
SELECT * FROM user_identity WHERE issuer = $1 AND subject = $2;

-- name: CreateUserIdentity :one
INSERT INTO user_identity (user_id, issuer, subject, email)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: TouchUserIdentity :exec
UPDATE user_identity SET email = $2, last_login_at = now() WHERE id = $1;
