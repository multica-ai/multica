SET LOCAL lock_timeout = '2s';
ALTER TABLE task_message ADD COLUMN subagent jsonb;
