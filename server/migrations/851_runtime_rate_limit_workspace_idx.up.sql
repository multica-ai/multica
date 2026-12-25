-- ListWorkspaceRuntimeRateLimits reads all snapshots in a workspace for the
-- bottom-bar quota popover and runtime list without N+1 per-runtime queries.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_runtime_rate_limit_workspace_id
ON runtime_rate_limit (workspace_id);
