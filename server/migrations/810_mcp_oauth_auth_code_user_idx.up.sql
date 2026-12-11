-- MUL-10994: account deletion removes the user's MCP OAuth auth codes
-- (DeleteMCPOAuthDataByUser).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_oauth_auth_code_user ON mcp_oauth_auth_code (user_id);
