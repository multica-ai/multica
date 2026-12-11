-- MUL-10895: Leads with owner_id for workspace-scoped private folder queries
-- and cross-workspace account deletion (MUL-10631).
CREATE INDEX CONCURRENTLY IF NOT EXISTS doc_folder_owner_private_idx ON doc_folder (owner_id, workspace_id) WHERE visibility = 'private';
