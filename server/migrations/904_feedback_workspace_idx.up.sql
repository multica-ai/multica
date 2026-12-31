-- Workspace teardown detaches the workspace's feedback
-- (DeleteWorkspaceAdministration), and feedback has no other path to its
-- workspace: user_id is the only other key. Without this index that UPDATE
-- read the whole table (MUL-11574). Feedback without a workspace is never
-- looked up this way. Keep this as the migration's only statement: PostgreSQL
-- rejects CREATE INDEX CONCURRENTLY inside a transaction.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_feedback_workspace
    ON feedback (workspace_id)
    WHERE workspace_id IS NOT NULL;
