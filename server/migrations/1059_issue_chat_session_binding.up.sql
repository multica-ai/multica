-- Bind a chat session to an issue and allow a session-only model override.
-- agent_task_queue.issue_chat_session_id links issue execution to its bound
-- session without changing chat_session_id, which the daemon uses to classify
-- chat tasks (see 24C). chat_message.comment_id makes comment mirroring
-- idempotent. No foreign keys: the application owns cleanup.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS issue_id UUID;
ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS model TEXT;
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS issue_chat_session_id UUID;
ALTER TABLE chat_message ADD COLUMN IF NOT EXISTS comment_id UUID;
