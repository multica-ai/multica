-- MUL-12175: "does this issue have unfinished work" could only enter through
-- idx_agent_task_queue_issue_id_keyset or idx_agent_task_queue_agent, so
-- ListIssuesWithActiveWork read every task its issues ever had, and
-- ListWorkspaceWakeups every unfinished task of the rule's agent. A task leaves
-- this index when it finishes, so the index stays as small as the number of
-- unfinished tasks.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_issue_unfinished
    ON agent_task_queue (issue_id, agent_id)
    WHERE status IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory');
