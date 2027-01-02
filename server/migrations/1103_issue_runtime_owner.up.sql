-- Persistent per-issue default smart-runtime owner.
-- Intentionally has no foreign key on "user"(id) (matching MUL-11572);
-- workspace membership and departed-user fail-closed checks live in application code.
ALTER TABLE issue
    ADD COLUMN IF NOT EXISTS runtime_owner_user_id UUID,
    ADD COLUMN IF NOT EXISTS runtime_owner_updated_at TIMESTAMPTZ;
