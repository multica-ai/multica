CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_github_pull_request_workspace
    ON github_pull_request (workspace_id);
