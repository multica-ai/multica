-- MUL-10948: Audit log table for external Multica MCP tool calls and resource reads.
-- No foreign keys (repo rule): workspace teardown and account deletion clean up
-- mcp_audit_log in application code.
-- Indexes are built concurrently in migrations 804–807.

CREATE TABLE IF NOT EXISTS mcp_audit_log (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id  UUID NOT NULL,
    user_id       UUID NOT NULL,
    auth_type     TEXT NOT NULL CHECK (auth_type IN ('oauth', 'pat')),
    credential_id UUID,
    client_name   TEXT NOT NULL DEFAULT '',
    method        TEXT NOT NULL,
    target        TEXT NOT NULL DEFAULT '',
    status        TEXT NOT NULL CHECK (status IN ('ok', 'error', 'scope_denied')),
    error_code    TEXT NOT NULL DEFAULT '',
    error_message TEXT NOT NULL DEFAULT '',
    duration_ms   INTEGER NOT NULL DEFAULT 0,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
