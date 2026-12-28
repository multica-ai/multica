-- MUL-11566: nothing looks a task up by escalation_for_task_id; queries only
-- test it for NULL on rows they already found through another index. The
-- column has no foreign key (migration 128).
DROP INDEX CONCURRENTLY IF EXISTS idx_agent_task_queue_escalation_for;
