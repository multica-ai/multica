-- MUL-11359: issue delete clears the child events that name the deleted issue
-- as the child while holding the workspace's issue-blocker graph lock. No index
-- covered child_id, so every delete scanned the whole table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_child_event_child ON issue_child_event (child_id);
