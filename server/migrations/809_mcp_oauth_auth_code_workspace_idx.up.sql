-- MUL-10994: workspace deletion removes the workspace's MCP OAuth auth codes
-- (DeleteWorkspaceMCPOAuthData); grants and tokens already have workspace indexes.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_mcp_oauth_auth_code_workspace ON mcp_oauth_auth_code (workspace_id);
