CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_project_flowback_pending
    ON project_flowback_event (project_id, created_at)
    WHERE processed_at IS NULL;
