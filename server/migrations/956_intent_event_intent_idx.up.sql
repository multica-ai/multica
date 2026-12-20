-- Serves the intent detail timeline, newest first.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_intent_event_intent_created
    ON intent_event (intent_id, created_at DESC);
