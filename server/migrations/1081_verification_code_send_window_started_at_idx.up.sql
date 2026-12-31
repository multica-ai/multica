CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_verification_code_send_window_started_at
    ON verification_code_send (window_started_at);
