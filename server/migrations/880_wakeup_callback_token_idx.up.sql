-- Callback delivery looks a credential up by its hash; one hash, one rule.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_wakeup_callback_token_hash
    ON wakeup_callback (token_hash);
