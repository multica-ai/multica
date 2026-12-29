CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_two_factor_grant_user
    ON two_factor_grant (user_id, target_type, owner_id, target_id, created_at DESC);
