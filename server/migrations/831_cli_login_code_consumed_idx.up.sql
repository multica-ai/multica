-- MUL-11258: the same sweep deletes used-link markers once their retention
-- passes. This partial index holds only markers, ordered by when the login
-- succeeded, so that branch reads the expired markers instead of the whole
-- table.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cli_login_code_consumed
    ON cli_login_code (consumed_at)
    WHERE consumed_at IS NOT NULL;
