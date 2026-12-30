-- One open or completed cleanup per session. The same Qoder session can be
-- referenced by several tasks of one chat or issue, so a delete that collects
-- DISTINCT session ids still must not queue it twice. Failed and skipped rows
-- are excluded: a later delete may legitimately ask again.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_qoder_session_cleanup_session
    ON qoder_session_cleanup (workspace_id, session_id)
    WHERE status IN ('pending', 'in_progress', 'done');
