-- MUL-11564: idx_agent_task_queue_issue_id is a leading prefix of
-- idx_agent_task_queue_issue_id_keyset (issue_id, id) from migration 279, which
-- serves every lookup this index served.
DROP INDEX CONCURRENTLY IF EXISTS idx_agent_task_queue_issue_id;
