-- Bound the work of deleting an account or revoking a membership.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_notification_level_user
    ON issue_notification_level (user_id, workspace_id);
