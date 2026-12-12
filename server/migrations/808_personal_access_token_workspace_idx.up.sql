-- MUL-10994: workspace deletion removes PATs pinned to the workspace
-- (DeleteWorkspacePersonalAccessTokens). Only workspace-bound PATs set
-- workspace_id, so the index skips the global tokens.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_personal_access_token_workspace ON personal_access_token (workspace_id) WHERE workspace_id IS NOT NULL;
