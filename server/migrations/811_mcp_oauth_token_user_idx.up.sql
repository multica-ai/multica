-- MUL-10994: account deletion removes the user's MCP OAuth tokens
-- (DeleteMCPOAuthDataByUser), including rotated and revoked ones.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_oauth_token_user ON mcp_oauth_token (user_id);
