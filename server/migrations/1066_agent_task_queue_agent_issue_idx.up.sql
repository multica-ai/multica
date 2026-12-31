-- MUL-10903: ListMetAgentNames looks up the issues an agent ran for.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_agent_issue
    ON agent_task_queue (agent_id, issue_id)
    WHERE issue_id IS NOT NULL;
