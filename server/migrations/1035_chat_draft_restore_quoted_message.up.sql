-- A message returned to the composer keeps the quote it was sent with
-- (MUL-12061). Separate from 1034 because writers touch chat_message and
-- chat_draft_restore in either order; one statement locking both could
-- deadlock with them.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_draft_restore
    ADD COLUMN IF NOT EXISTS quoted_message_id UUID;
