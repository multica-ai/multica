-- MUL-12898: preserve the workspace scope selected during global MCP OAuth
-- consent. Legacy workspace_id remains populated for old clients and for
-- workspace-scoped resources. No foreign keys (repository rule).
ALTER TABLE mcp_oauth_auth_code
    ADD COLUMN IF NOT EXISTS workspace_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS all_workspaces BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE mcp_oauth_grant
    ADD COLUMN IF NOT EXISTS workspace_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS all_workspaces BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE mcp_oauth_token
    ADD COLUMN IF NOT EXISTS workspace_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS all_workspaces BOOLEAN NOT NULL DEFAULT false;
