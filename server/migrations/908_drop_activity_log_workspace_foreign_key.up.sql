-- MUL-11574: retire the 28 legacy foreign keys to workspace (MUL-11569), one
-- referencing table per migration, 908-935. The application owns
-- both of their jobs:
--
--   - on delete, workspace teardown deletes every row that points at the
--     workspace before it deletes the workspace row, and detaches feedback
--     (TestDeleteWorkspace_ClearsWorkspaceTablesBeforeTheWorkspaceRow);
--   - on write, every insert into these tables takes the FOR KEY SHARE lock
--     on the workspace row that the keys used to take (the workspace write
--     fence, see LockWorkspaceForDelete).
--
-- Both shipped a release before these migrations (MUL-11574), so a server
-- still rolling out does not rely on the keys either.
--
-- DROP CONSTRAINT is catalog-only, but it takes ACCESS EXCLUSIVE on both the
-- referencing table and workspace, which almost every request reads. Each
-- drop runs alone, so workspace is held only for its own catalog update, and
-- fails fast to be retried on the next run rather than queueing traffic
-- behind a pending lock, the same as 825.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE activity_log DROP CONSTRAINT IF EXISTS activity_log_workspace_id_fkey;
