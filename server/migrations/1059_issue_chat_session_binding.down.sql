SET LOCAL lock_timeout = '2s';

ALTER TABLE chat_message DROP COLUMN IF EXISTS comment_id;
ALTER TABLE agent_task_queue DROP COLUMN IF EXISTS issue_chat_session_id;
ALTER TABLE chat_session DROP COLUMN IF EXISTS model;
ALTER TABLE chat_session DROP COLUMN IF EXISTS issue_id;
