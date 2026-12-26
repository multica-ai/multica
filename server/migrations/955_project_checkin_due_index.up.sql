CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_project_checkin_due
    ON project (checkin_next_at)
    WHERE checkin_enabled = TRUE AND archived_at IS NULL AND checkin_next_at IS NOT NULL;
