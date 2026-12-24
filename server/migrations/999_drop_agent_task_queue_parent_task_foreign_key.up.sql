-- MUL-11577: retire agent_task_queue's legacy self-referencing foreign key on
-- parent_task_id (MUL-11569). The drop runs alone, so it holds only
-- agent_task_queue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_parent_task_id_fkey;
