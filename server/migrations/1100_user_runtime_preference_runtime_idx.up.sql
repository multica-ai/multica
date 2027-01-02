CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_user_runtime_preference_runtime
    ON user_runtime_preference (runtime_id)
    WHERE runtime_id IS NOT NULL;
