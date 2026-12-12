CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_oauth_auth_code_expires ON mcp_oauth_auth_code (expires_at);
