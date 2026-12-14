-- One open or completed cleanup per session and action. The same Qoder
-- session can be referenced by several tasks of one chat or issue, so a
-- delete that collects DISTINCT session ids still must not queue it twice.
-- Failed and skipped rows are excluded: a later delete may legitimately ask
-- again (for example after the connection is re-authenticated).
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_qoder_session_cleanup_session_action
    ON qoder_session_cleanup (workspace_id, session_id, action)
    WHERE status IN ('pending', 'in_progress', 'done');
