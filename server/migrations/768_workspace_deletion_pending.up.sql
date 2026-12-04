-- Set when an account deletion has settled that it will delete a workspace
-- nobody else is in (MUL-10578), under the workspace row lock. CreateMember
-- adds nobody to a workspace with it set, so the members counted under that
-- lock stay the members until the deletion is done.
ALTER TABLE workspace ADD COLUMN IF NOT EXISTS deletion_pending_at TIMESTAMPTZ;
