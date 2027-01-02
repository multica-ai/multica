ALTER TABLE agent_task_queue
    DROP CONSTRAINT IF EXISTS agent_task_queue_runtime_config_source_check;

ALTER TABLE agent_task_queue
    ADD CONSTRAINT agent_task_queue_runtime_config_source_check
    CHECK (
        runtime_config_source IS NULL
        OR runtime_config_source IN ('shared', 'user_override', 'user_preference', 'recommended_match', 'default_user_runtime')
    ) NOT VALID;

ALTER TABLE agent_task_queue VALIDATE CONSTRAINT agent_task_queue_runtime_config_source_check;
