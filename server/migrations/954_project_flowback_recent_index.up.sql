CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_project_flowback_recent
    ON project_flowback_event (project_id, processed_at DESC)
    WHERE processed_at IS NOT NULL AND task_id IS NOT NULL;
