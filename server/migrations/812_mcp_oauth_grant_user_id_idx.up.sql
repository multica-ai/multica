-- MUL-10994: account deletion removes every MCP OAuth grant the user owns
-- (DeleteMCPOAuthDataByUser). idx_mcp_oauth_grant_user (migration 799) only
-- covers grants that are not revoked, so it cannot serve this delete.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_oauth_grant_user_id ON mcp_oauth_grant (user_id);
