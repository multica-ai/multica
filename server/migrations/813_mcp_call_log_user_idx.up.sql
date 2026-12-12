-- MUL-10994: account deletion removes the user's MCP call logs across
-- workspaces (DeleteMCPCallLogsByUser). The existing call-log indexes all
-- lead with workspace_id, so none can serve a user_id-only filter.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_call_log_user ON mcp_call_log (user_id);
