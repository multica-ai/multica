-- Account suspension: every authentication path refuses an account whose
-- suspended_at is set, until an operator clears it. Nothing else about the
-- account changes. suspended_by is the operator's name as they gave it, not a
-- user id.
ALTER TABLE "user"
    ADD COLUMN IF NOT EXISTS suspended_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS suspended_by TEXT,
    ADD COLUMN IF NOT EXISTS suspended_reason TEXT;
