CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_skill_group_workspace_name
    ON skill_group (workspace_id, LOWER(name));
