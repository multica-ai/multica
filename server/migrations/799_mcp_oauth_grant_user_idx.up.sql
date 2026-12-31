CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_oauth_grant_user ON mcp_oauth_grant (user_id, created_at DESC) WHERE revoked_at IS NULL;
