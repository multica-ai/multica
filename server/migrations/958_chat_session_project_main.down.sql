SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_session
    DROP COLUMN IF EXISTS is_project_main;
