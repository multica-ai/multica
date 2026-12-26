CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_user_runtime_preference_workspace_user
    ON user_runtime_preference (workspace_id, user_id);
