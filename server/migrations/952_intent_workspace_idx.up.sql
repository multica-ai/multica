-- Serves the per-workspace intent list, ordered by position.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_intent_workspace_position
    ON intent (workspace_id, position, created_at);
