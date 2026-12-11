-- Native Lark/Feishu CLI app connections (MUL-11014).
-- Credentials (app_secret, access_token, refresh_token) are sealed with
-- MULTICA_APPS_SECRET_KEY and never leave the server; agents reach Feishu/Lark
-- through the daemon's task-scoped auth sidecar and /api/apps/lark/proxy.

CREATE TABLE IF NOT EXISTS lark_app_connection (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    app_slug           TEXT NOT NULL DEFAULT 'feishu',
    scope              TEXT NOT NULL CHECK (scope IN ('team', 'personal')),
    owner_id           UUID NOT NULL,
    workspace_id       UUID NOT NULL,
    connected_by       UUID NOT NULL,
    brand              TEXT NOT NULL DEFAULT 'feishu' CHECK (brand IN ('feishu', 'lark')),
    app_id             TEXT NOT NULL,
    -- Sealed with MULTICA_APPS_SECRET_KEY; cleared on revoke.
    app_secret         BYTEA,
    access_token       BYTEA,
    refresh_token      BYTEA,
    expires_at         TIMESTAMPTZ,
    refresh_expires_at TIMESTAMPTZ,
    granted_scopes     TEXT NOT NULL DEFAULT '',
    account_name       TEXT NOT NULL DEFAULT '',
    open_id            TEXT NOT NULL DEFAULT '',
    status             TEXT NOT NULL DEFAULT 'pending_auth'
        CHECK (status IN ('pending_auth', 'active', 'expired', 'revoked')),
    connected_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at       TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
