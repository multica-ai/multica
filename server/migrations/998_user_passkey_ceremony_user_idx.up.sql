-- Starting a passkey ceremony replaces the account's earlier one for the same
-- purpose, found by user_id (MUL-11964).
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_user_passkey_ceremony_user
    ON user_passkey_ceremony (user_id);
