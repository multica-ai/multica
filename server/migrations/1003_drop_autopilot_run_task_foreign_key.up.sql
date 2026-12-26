-- MUL-11577: retire autopilot_run's legacy foreign key to agent_task_queue
-- (MUL-11569). The drop runs alone, so it holds only autopilot_run and
-- agent_task_queue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE autopilot_run DROP CONSTRAINT IF EXISTS autopilot_run_task_id_fkey;
