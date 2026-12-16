-- Fails while an archived agent shares its name with another agent in the same
-- workspace; rename one of them before rolling back.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS agent_workspace_name_unique
    ON agent (workspace_id, name);
