-- MUL-11566: no query enters agent_task_queue through originator_user_id.
-- Dispatch reads the column off a task it already fetched by id, and every
-- filter on it also pins agent_id (idx_agent_task_queue_agent) or issue_id.
-- The column has no foreign key (migration 129).
DROP INDEX CONCURRENTLY IF EXISTS agent_task_queue_originator_user_id_idx;
