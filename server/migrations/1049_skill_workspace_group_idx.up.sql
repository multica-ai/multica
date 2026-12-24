CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_skill_workspace_group
    ON skill (workspace_id, group_id)
    WHERE group_id IS NOT NULL;
