-- The instance's single OIDC identity provider, configured by instance admins
-- (MULTICA_INSTANCE_ADMIN_EMAILS). One row, id 'default'. The client secret is
-- sealed with MULTICA_AUTH_SECRET_KEY and never leaves the server.
CREATE TABLE IF NOT EXISTS instance_sso_provider (
    id TEXT PRIMARY KEY CHECK (id = 'default'),
    enabled BOOLEAN NOT NULL DEFAULT false,
    display_name TEXT NOT NULL DEFAULT '',
    issuer_url TEXT NOT NULL DEFAULT '',
    client_id TEXT NOT NULL DEFAULT '',
    client_secret_encrypted BYTEA,
    scopes TEXT NOT NULL DEFAULT 'openid email profile',
    oidc_only BOOLEAN NOT NULL DEFAULT false,
    updated_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
