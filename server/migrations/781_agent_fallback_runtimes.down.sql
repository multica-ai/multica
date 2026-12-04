ALTER TABLE agent_task_queue
  DROP COLUMN IF EXISTS fallback_reason,
  DROP COLUMN IF EXISTS fallback_index,
  DROP COLUMN IF EXISTS service_tier,
  DROP COLUMN IF EXISTS thinking_level,
  DROP COLUMN IF EXISTS model;

ALTER TABLE agent
  DROP COLUMN IF EXISTS fallback_runtimes;