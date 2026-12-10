CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_audit_log_workspace_created ON mcp_audit_log (workspace_id, created_at DESC, id DESC);
