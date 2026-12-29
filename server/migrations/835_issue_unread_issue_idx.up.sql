-- MUL-11359: issue delete clears an issue's unread markers by issue_id while
-- holding the workspace's issue-blocker graph lock. The primary key leads with
-- workspace_id and user_id, so every delete scanned the whole table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_unread_issue ON issue_unread (issue_id);
