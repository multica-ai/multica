-- MUL-11359: issue delete clears an issue's negotiated capabilities by issue_id
-- while holding the workspace's issue-blocker graph lock. The only index leads
-- with task_id, so every delete scanned the whole table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_supplement_capability_issue ON task_supplement_capability (issue_id);
