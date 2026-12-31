-- Account deletion and a two-step verification reset remove a user's pending
-- sign-ins by user_id (MUL-11964).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_auth_login_challenge_user
    ON auth_login_challenge (user_id);
