-- MUL-11185: agent names are unique among a workspace's active agents only, so
-- archiving an agent frees its name. Built before 820 drops the table-wide
-- constraint from 046, so a duplicate active name is refused throughout.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS agent_workspace_active_name_unique
    ON agent (workspace_id, name)
    WHERE archived_at IS NULL;
