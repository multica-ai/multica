-- MUL-11577: retire task_token's legacy foreign key on task_id to
-- agent_task_queue (MUL-11569). The drop runs alone, so it holds only
-- task_token and agent_task_queue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE task_token DROP CONSTRAINT IF EXISTS task_token_task_id_fkey;
