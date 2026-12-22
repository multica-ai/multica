CREATE INDEX CONCURRENTLY IF NOT EXISTS notebook_source ON notebook_entry(source_session) WHERE source_session IS NOT NULL;
