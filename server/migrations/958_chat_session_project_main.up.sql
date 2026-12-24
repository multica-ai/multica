-- Project Workbench (MUL-11612): marks a project's main chat. Split out of 953
-- so the chat_session lock is never held while the run waits on another table.
-- Databases that ran the earlier combined 953 already have the column, and IF
-- NOT EXISTS makes this a no-op there.
--
-- Constant default, so metadata-only. Fail fast on a busy table instead of
-- queueing ACCESS EXCLUSIVE in front of every chat query.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_session
    ADD COLUMN IF NOT EXISTS is_project_main BOOLEAN NOT NULL DEFAULT FALSE;
