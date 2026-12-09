-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction
-- or share a multi-command migration file.
--
-- Serves the per-agent in-flight task lookups: CountRunningTasks (the claim's
-- per-agent concurrency check), RefreshAgentStatusFromTasks, and the
-- ClaimAgentTask NOT EXISTS probe for an active task on the same issue, chat,
-- or doc. Neither existing index fits that access path:
--   - idx_agent_task_queue_agent (agent_id, status) from 001_init covers every
--     historical task, so it is large and grows with the agent's history;
--   - idx_agent_task_queue_runtime_active (606) carries the same small partial
--     predicate but has no agent_id, so using it for an agent lookup reads
--     every in-flight task in the database and filters by agent.
-- This index has the same tiny footprint as 606 and seeks straight to one
-- agent's in-flight rows.
--
-- The planner can only use a partial index when the query's status filter
-- provably implies this predicate: keep callers on literal subsets of these
-- three statuses. A parameterized form such as status = ANY($2) cannot use it.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_agent_active
    ON agent_task_queue (agent_id, status)
    WHERE status IN ('dispatched', 'running', 'waiting_local_directory');
