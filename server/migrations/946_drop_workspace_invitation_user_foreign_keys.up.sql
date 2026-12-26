-- MUL-11571: retire workspace_invitation's legacy foreign keys to "user"
-- (MUL-11569). Nothing deletes a user row, and the two drops run alone so they
-- hold "user" only for their own catalog update (see 936).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE workspace_invitation DROP CONSTRAINT IF EXISTS workspace_invitation_invitee_user_id_fkey;
ALTER TABLE workspace_invitation DROP CONSTRAINT IF EXISTS workspace_invitation_inviter_id_fkey;
