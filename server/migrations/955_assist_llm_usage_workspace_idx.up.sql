-- The context-attribution dashboard aggregates assist-LLM spend by workspace
-- and time window.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_assist_llm_usage_workspace_created
    ON assist_llm_usage (workspace_id, created_at DESC);
