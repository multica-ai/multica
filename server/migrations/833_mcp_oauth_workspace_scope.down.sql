ALTER TABLE mcp_oauth_token
    DROP COLUMN IF EXISTS all_workspaces,
    DROP COLUMN IF EXISTS workspace_ids;

ALTER TABLE mcp_oauth_grant
    DROP COLUMN IF EXISTS all_workspaces,
    DROP COLUMN IF EXISTS workspace_ids;

ALTER TABLE mcp_oauth_auth_code
    DROP COLUMN IF EXISTS all_workspaces,
    DROP COLUMN IF EXISTS workspace_ids;
