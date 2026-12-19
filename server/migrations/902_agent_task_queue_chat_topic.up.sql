-- The chat topic a chat turn belongs to. The claim resumes that topic's own
-- session, and terminal paths write the topic's resume pointer instead of the
-- chat's. NULL for general turns and every non-chat task.
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS chat_topic_id UUID;
