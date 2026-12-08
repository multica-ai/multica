CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS agent_task_model_task_uidx
    ON agent_task_model (task_id);
