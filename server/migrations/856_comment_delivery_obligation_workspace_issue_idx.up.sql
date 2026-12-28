-- Issue cancellation and workspace deletion clear pending comment inputs by
-- issue and by workspace. Without this index both scan every workspace's queue.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_comment_delivery_obligation_workspace_issue
    ON comment_delivery_obligation (workspace_id, issue_id);
