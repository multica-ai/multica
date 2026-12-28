CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_project
    ON issue (project_id);
