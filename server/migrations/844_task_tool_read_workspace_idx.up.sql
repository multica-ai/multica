-- Workspace attribution dashboard scans recent tool reads by workspace and
-- time.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_tool_read_workspace_created
    ON task_tool_read (workspace_id, created_at DESC);
