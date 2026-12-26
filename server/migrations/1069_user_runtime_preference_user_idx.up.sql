CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_user_runtime_preference_user
    ON user_runtime_preference (user_id);
