-- An account's passkeys are listed by user_id at every sign-in that reaches
-- the second step and on the settings page (MUL-11964).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_user_passkey_user
    ON user_passkey (user_id);
