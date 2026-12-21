-- MUL-11359: issue delete clears an issue's supplement receipts by issue_id
-- while holding the workspace's issue-blocker graph lock. Both existing indexes
-- lead with task_id or comment_id, so every delete scanned the whole table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_supplement_issue ON task_supplement (issue_id);
