-- Restore migration 142's fallback. Where the up migration kept it, IF NOT
-- EXISTS makes this a no-op.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_project_description_trgm
    ON project USING gin (LOWER(COALESCE(description, '')) gin_trgm_ops);
