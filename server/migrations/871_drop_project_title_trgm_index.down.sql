-- Restore migration 141's fallback. Where the up migration kept it, IF NOT
-- EXISTS makes this a no-op.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_project_title_trgm
    ON project USING gin (LOWER(title) gin_trgm_ops);
