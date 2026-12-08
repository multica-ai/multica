CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_workspace_last_activity_id_desc
    ON issue (workspace_id, last_activity_at DESC NULLS LAST, id DESC);
