CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_mcp_oauth_token_hash ON mcp_oauth_token (token_hash);
