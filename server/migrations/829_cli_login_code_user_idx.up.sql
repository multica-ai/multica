-- MUL-11258: account deletion removes a user's codes (DeleteCLILoginCodesByUser)
-- inside its transaction. Without an index on user_id that delete scanned the
-- whole table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cli_login_code_user
    ON cli_login_code (user_id);
