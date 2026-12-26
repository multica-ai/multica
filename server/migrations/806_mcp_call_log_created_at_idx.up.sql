CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_call_log_created_at
    ON mcp_call_log (created_at);
