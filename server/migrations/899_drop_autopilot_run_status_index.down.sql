CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_autopilot_run_status
    ON autopilot_run (autopilot_id, status)
    WHERE status IN ('issue_created', 'running');
