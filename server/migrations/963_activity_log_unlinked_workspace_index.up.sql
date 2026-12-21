-- Workspace teardown (DeleteWorkspaceLeafData) deletes the workspace's activity
-- that has no issue, the agent environment audit rows. Found through the
-- issue_id IS NULL entries of idx_activity_log_issue_keyset, that statement
-- read those rows of every workspace on the platform (MUL-11712). Only rows
-- without an issue are indexed, so the index stays small. Keep this as the
-- migration's only statement: PostgreSQL rejects CREATE INDEX CONCURRENTLY
-- inside a transaction.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_activity_log_unlinked_workspace
    ON activity_log (workspace_id)
    WHERE issue_id IS NULL;
