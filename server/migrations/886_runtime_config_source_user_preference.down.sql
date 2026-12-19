UPDATE agent_task_queue
SET runtime_config_source = 'default_user_runtime'
WHERE runtime_config_source = 'user_preference';

ALTER TABLE agent_task_queue
    DROP CONSTRAINT IF EXISTS agent_task_queue_runtime_config_source_check;

ALTER TABLE agent_task_queue
    ADD CONSTRAINT agent_task_queue_runtime_config_source_check
    CHECK (
        runtime_config_source IS NULL
        OR runtime_config_source IN ('shared', 'user_override', 'recommended_match', 'default_user_runtime')
    ) NOT VALID;

ALTER TABLE agent_task_queue VALIDATE CONSTRAINT agent_task_queue_runtime_config_source_check;
