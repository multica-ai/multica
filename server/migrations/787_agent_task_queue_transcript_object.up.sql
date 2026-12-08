ALTER TABLE agent_task_queue
    ADD COLUMN IF NOT EXISTS transcript_object_key TEXT,
    ADD COLUMN IF NOT EXISTS transcript_message_count INT NOT NULL DEFAULT 0;
