-- MUL-11992: two statements select this outbox by workspace, and neither had
-- an index it could use. Workspace deletion removes the workspace's rows in
-- every status, but uq_qoder_session_cleanup_session leaves out failed and
-- skipped rows, so the DELETE read the whole table while holding the teardown
-- transaction's locks. Saving a connection (ResumeQoderSessionCleanup) looks
-- for the workspace's pending rows that wait for credentials, and
-- idx_qoder_session_cleanup_due offers only status, so it read every
-- workspace's pending rows.
--
-- One index serves both: the delete uses the workspace_id prefix, and the
-- resume matches all three columns, so it does not read the workspace's own
-- finished rows either. It is not partial because the delete needs every status.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_qoder_session_cleanup_workspace
    ON qoder_session_cleanup (workspace_id, status, last_error_code);
