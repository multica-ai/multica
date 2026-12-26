CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_call_log_ws_user_created
    ON mcp_call_log (workspace_id, user_id, created_at DESC, id DESC);
