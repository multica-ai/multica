CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_escalation_for
    ON agent_task_queue (escalation_for_task_id)
    WHERE escalation_for_task_id IS NOT NULL;
