-- Restore migration 138's fallback. Where the up migration kept it, IF NOT
-- EXISTS makes this a no-op.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_title_trgm
    ON issue USING gin (LOWER(title) gin_trgm_ops);
