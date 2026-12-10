CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_audit_log_workspace_user_created ON mcp_audit_log (workspace_id, user_id, created_at DESC, id DESC);
