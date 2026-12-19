-- Serves intent deletion and the per-intent rollups.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_intent_intent
    ON issue_intent (intent_id);
