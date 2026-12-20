CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_workspace
    ON issue (workspace_id);
