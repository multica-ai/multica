-- Workspace teardown deletes every invitation of the workspace, whatever its
-- status (DeleteWorkspaceAdministration). The only workspace_id index,
-- idx_invitation_unique_pending, covers pending invitations alone, and an
-- invitation has no other owner to reach it through, so that DELETE read the
-- whole table (MUL-11574). Keep this as the migration's only statement:
-- PostgreSQL rejects CREATE INDEX CONCURRENTLY inside a transaction.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_workspace_invitation_workspace
    ON workspace_invitation (workspace_id);
