SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_session
    DROP COLUMN IF EXISTS session_rollover_at,
    DROP COLUMN IF EXISTS rolling_summary_updated_at,
    DROP COLUMN IF EXISTS rolling_summary_cursor_id,
    DROP COLUMN IF EXISTS rolling_summary_cursor_at,
    DROP COLUMN IF EXISTS rolling_summary;
