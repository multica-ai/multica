ALTER TABLE agent
  ADD COLUMN fallback_runtimes JSONB NOT NULL DEFAULT '[]'::jsonb;

ALTER TABLE agent_task_queue
  ADD COLUMN model TEXT,
  ADD COLUMN thinking_level TEXT,
  ADD COLUMN service_tier TEXT,
  ADD COLUMN fallback_index INT NOT NULL DEFAULT 0,
  ADD COLUMN fallback_reason TEXT;