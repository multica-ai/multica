-- A comment can have very few calls even in a busy workspace. Seek to
-- that comment before walking its logs in cursor order for either scope.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_call_log_ws_comment
    ON mcp_call_log (workspace_id, target_id, created_at DESC, id DESC)
    WHERE target_type = 'comment';
