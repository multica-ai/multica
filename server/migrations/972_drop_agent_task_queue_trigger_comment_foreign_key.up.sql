-- MUL-11576: retire agent_task_queue's legacy foreign key to comment
-- (MUL-11569). The drop runs alone, so it holds only agent_task_queue and
-- comment (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_trigger_comment_id_fkey;
