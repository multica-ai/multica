-- DeleteWorkspaceIssueRoots deletes a workspace's cursors by workspace_id;
-- without this index it scans every workspace's rows inside the delete transaction.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_notify_cursor_workspace_id
    ON issue_notify_cursor (workspace_id);
