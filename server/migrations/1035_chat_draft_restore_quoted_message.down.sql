SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_draft_restore
    DROP COLUMN IF EXISTS quoted_message_id;
