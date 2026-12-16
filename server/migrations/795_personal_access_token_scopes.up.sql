-- MUL-10911: Optional scopes and workspace binding for personal access tokens.
-- NULL or empty scopes preserve legacy full-access behavior (CLI, daemon, REST API);
-- explicit scopes (e.g. mcp:read, mcp:write) restrict the token to those surfaces.
-- workspace_id optionally pins the token to a single workspace (no FK per migration rules).
ALTER TABLE personal_access_token ADD COLUMN IF NOT EXISTS scopes TEXT[];
ALTER TABLE personal_access_token ADD COLUMN IF NOT EXISTS workspace_id UUID;
