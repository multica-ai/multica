-- Persisted audit/activity log for external Multica MCP tool calls (MUL-10961).
-- Workspace- and user-scoped with 30-day scheduled retention pruning.
CREATE TABLE IF NOT EXISTS mcp_call_log (
    id UUID PRIMARY KEY,
    workspace_id UUID,
    user_id UUID NOT NULL,
    auth_type TEXT NOT NULL DEFAULT 'pat',
    token_id UUID,
    grant_id UUID,
    token_name TEXT NOT NULL DEFAULT '',
    token_prefix TEXT NOT NULL DEFAULT '',
    client_name TEXT NOT NULL DEFAULT '',
    tool_name TEXT NOT NULL,
    action_kind TEXT NOT NULL CHECK (action_kind IN ('read', 'write')),
    status TEXT NOT NULL CHECK (status IN ('ok', 'error', 'denied')),
    error_message TEXT NOT NULL DEFAULT '',
    duration_ms INTEGER NOT NULL DEFAULT 0,
    target_type TEXT NOT NULL DEFAULT '',
    target_id TEXT NOT NULL DEFAULT '',
    issue_id UUID,
    issue_identifier TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
