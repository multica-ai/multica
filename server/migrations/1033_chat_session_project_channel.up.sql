-- A discussion queue is never a private chat, even after project deletion.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';
ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS is_project_channel boolean NOT NULL DEFAULT false;
