-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction
-- or share a multi-command migration file.
--
-- Backs mikamigration's legacy-Mika graduation and post-cutover drain pass
-- (WHERE kind = 'user' AND system_key = 'mika'). Once all legacy Mika rows are
-- graduated, this partial index holds zero entries so rolling-upgrade drain
-- checks remain an instant empty-index probe.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_legacy_mika
    ON agent (id)
    WHERE kind = 'user' AND system_key = 'mika';
