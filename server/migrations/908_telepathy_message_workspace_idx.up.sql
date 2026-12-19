-- Workspace teardown deletes a workspace's rows.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_telepathy_message_workspace
    ON telepathy_message (workspace_id);
