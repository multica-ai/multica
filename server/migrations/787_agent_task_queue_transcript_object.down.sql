ALTER TABLE agent_task_queue
    DROP COLUMN IF EXISTS transcript_message_count,
    DROP COLUMN IF EXISTS transcript_object_key;
