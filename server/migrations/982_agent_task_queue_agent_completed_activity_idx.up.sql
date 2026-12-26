-- GetWorkspaceAgentActivity30d reads every agent's tasks completed in the last
-- 30 days. The only per-agent indexes it could use either lack completed_at
-- (idx_agent_task_queue_agent: agent_id, status), so the 30-day bound is a
-- heap-side filter over each agent's entire task history, or exclude cancelled
-- runs (idx_agent_task_queue_agent_terminal_latest), which this query counts.
--
-- (agent_id, completed_at) makes the window an index range per agent, and
-- INCLUDE carries the remaining columns the aggregate reads, so the scan can
-- stay index-only. The partial predicate matches the query's
-- completed_at IS NOT NULL verbatim and keeps in-flight rows out of the index:
-- a row enters it once, when it gets its completion time.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_agent_completed_activity
    ON agent_task_queue (agent_id, completed_at)
    INCLUDE (status, started_at)
    WHERE completed_at IS NOT NULL;
