-- One folder per name among siblings, case-insensitively; top-level folders
-- (parent_id NULL) are siblings of each other. Also the lookup for listing a
-- workspace's folders.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_project_folder_parent_name
    ON project_folder (workspace_id, parent_id, LOWER(name)) NULLS NOT DISTINCT;
