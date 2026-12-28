-- MUL-11359: issue delete clears the child events that name the deleted issue
-- as the parent, processed ones included, while holding the workspace's
-- issue-blocker graph lock. The parent_id index from 560 holds only
-- unprocessed events, so every delete scanned the whole table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_child_event_parent ON issue_child_event (parent_id);
