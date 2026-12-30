-- Rows marked 'revoked' must be removed or transitioned before rolling back;
-- the restored constraint rejects 'revoked' on the next write.
ALTER TABLE workspace_invitation
    DROP CONSTRAINT IF EXISTS workspace_invitation_status_check,
    ADD CONSTRAINT workspace_invitation_status_check
    CHECK (status IN ('pending', 'accepted', 'declined', 'expired')) NOT VALID;
