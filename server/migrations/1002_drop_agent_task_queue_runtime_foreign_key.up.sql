-- MUL-11577: retire agent_task_queue's legacy foreign key to agent_runtime
-- (MUL-11569). The drop runs alone, so it holds only agent_task_queue and
-- agent_runtime (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_runtime_id_fkey;
