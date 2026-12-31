-- MUL-10895: Leads with owner_id so both workspace-scoped private doc lookups
-- and cross-workspace account deletion (MUL-10631) use the index.
CREATE INDEX CONCURRENTLY IF NOT EXISTS doc_owner_private_idx ON doc (owner_id, workspace_id) WHERE visibility = 'private';
