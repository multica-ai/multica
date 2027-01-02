ALTER TABLE issue
    DROP COLUMN IF EXISTS runtime_owner_updated_at,
    DROP COLUMN IF EXISTS runtime_owner_user_id;
