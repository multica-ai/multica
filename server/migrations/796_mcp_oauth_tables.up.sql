-- MUL-10948: OAuth 2.1 tables for Multica public MCP zero-secret client connections.
-- No foreign keys (repo rule): workspace teardown and account deletion clean up
-- mcp_oauth_auth_code, mcp_oauth_grant, and mcp_oauth_token in application code.
-- Indexes are built concurrently in migrations 797–802.

CREATE TABLE IF NOT EXISTS mcp_oauth_client (
    client_id                  TEXT PRIMARY KEY,
    client_secret_hash         TEXT,
    client_name                TEXT NOT NULL,
    redirect_uris              JSONB NOT NULL DEFAULT '[]'::jsonb,
    token_endpoint_auth_method TEXT NOT NULL DEFAULT 'none',
    client_uri                 TEXT NOT NULL DEFAULT '',
    created_at                 TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_used_at               TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS mcp_oauth_auth_code (
    code_hash      TEXT PRIMARY KEY,
    client_id      TEXT NOT NULL,
    user_id        UUID NOT NULL,
    workspace_id   UUID NOT NULL,
    scopes         TEXT[] NOT NULL,
    redirect_uri   TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    resource       TEXT NOT NULL DEFAULT '',
    expires_at     TIMESTAMPTZ NOT NULL,
    consumed_at    TIMESTAMPTZ,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS mcp_oauth_grant (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      UUID NOT NULL,
    workspace_id UUID NOT NULL,
    client_id    TEXT NOT NULL,
    client_name  TEXT NOT NULL,
    scopes       TEXT[] NOT NULL,
    resource     TEXT NOT NULL DEFAULT '',
    last_used_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at   TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS mcp_oauth_token (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    grant_id     UUID NOT NULL,
    user_id      UUID NOT NULL,
    workspace_id UUID NOT NULL,
    token_hash   TEXT NOT NULL,
    token_prefix TEXT NOT NULL DEFAULT '',
    token_type   TEXT NOT NULL CHECK (token_type IN ('access', 'refresh')),
    expires_at   TIMESTAMPTZ NOT NULL,
    rotated_at   TIMESTAMPTZ,
    revoked_at   TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
