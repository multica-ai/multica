-- Fails while two folders in a workspace share a name under different
-- parents; rename one of them before rolling back.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_project_folder_workspace_name
    ON project_folder (workspace_id, LOWER(name));
