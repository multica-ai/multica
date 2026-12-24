-- Expired pending sign-ins are swept by expires_at whenever a new one is
-- created (MUL-11964).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_auth_login_challenge_expires
    ON auth_login_challenge (expires_at);
