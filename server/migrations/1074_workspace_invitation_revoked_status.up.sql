-- MUL-12580: allow admin-revoked invitations to stay as soft-state 'revoked'
-- rows instead of being physically deleted, preserving accurate invitation
-- acceptance rate denominators. Widening a CHECK whitelist with NOT VALID is
-- catalog-only (no table scan).
ALTER TABLE workspace_invitation
    DROP CONSTRAINT IF EXISTS workspace_invitation_status_check,
    ADD CONSTRAINT workspace_invitation_status_check
    CHECK (status IN ('pending', 'accepted', 'declined', 'expired', 'revoked')) NOT VALID;
