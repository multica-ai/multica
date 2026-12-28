CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_first_executed_at
    ON issue (workspace_id, first_executed_at)
    WHERE first_executed_at IS NOT NULL;
