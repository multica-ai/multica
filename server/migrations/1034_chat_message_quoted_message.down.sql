SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_message
    DROP COLUMN IF EXISTS quoted_message_id;
