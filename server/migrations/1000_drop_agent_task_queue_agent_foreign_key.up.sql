-- MUL-11577: retire agent_task_queue's legacy foreign key to agent
-- (MUL-11569). The drop runs alone, so it holds only agent_task_queue and
-- agent (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_agent_id_fkey;
