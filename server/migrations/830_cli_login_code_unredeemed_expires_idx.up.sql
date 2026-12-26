-- MUL-11258: the sweep that runs before every mint (DeleteExpiredCLILoginCodes)
-- deletes expired unredeemed codes. This partial index holds only unredeemed
-- codes, so the sweep reads the expired ones instead of the whole table. Its
-- predicate must stay identical to the sweep's unredeemed branch.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cli_login_code_unredeemed_expires
    ON cli_login_code (expires_at)
    WHERE consumed_at IS NULL;
