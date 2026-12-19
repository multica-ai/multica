-- Serves the per-topic resume lookups (the last-session fallback, the
-- cancelled-pointer guard) and moving a merged topic's queued turns.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_chat_topic
    ON agent_task_queue (chat_topic_id, created_at DESC)
    WHERE chat_topic_id IS NOT NULL;
