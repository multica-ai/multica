-- Preset names are unique per workspace, case-insensitively, so a CLI flag or
-- API caller can name a preset unambiguously. Also serves the workspace list.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS agent_preset_workspace_name_unique
    ON agent_preset (workspace_id, lower(name));
