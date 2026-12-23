-- Project Chat long-session rolling summary & rollover cutoff (MUL-11913).
-- Metadata-only additive columns on chat_session (all nullable, no default
-- rewrite, no foreign keys). Fail fast on a busy table instead of queueing
-- ACCESS EXCLUSIVE in front of every chat query.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_session
    ADD COLUMN IF NOT EXISTS rolling_summary TEXT,
    ADD COLUMN IF NOT EXISTS rolling_summary_cursor_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS rolling_summary_cursor_id UUID,
    ADD COLUMN IF NOT EXISTS rolling_summary_updated_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS session_rollover_at TIMESTAMPTZ;
