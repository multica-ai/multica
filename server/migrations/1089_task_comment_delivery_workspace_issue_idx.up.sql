CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_comment_delivery_workspace_issue
    ON task_comment_delivery (workspace_id, issue_id, parent_id);
