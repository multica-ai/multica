-- The supervisor claims due rows by (status, next_attempt_at) on every tick.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_qoder_session_cleanup_due
    ON qoder_session_cleanup (status, next_attempt_at);
