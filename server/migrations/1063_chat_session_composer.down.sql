SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_session
    DROP COLUMN IF EXISTS available_commands,
    DROP COLUMN IF EXISTS context_tokens,
    DROP COLUMN IF EXISTS permission_mode;
