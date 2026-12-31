ALTER TABLE member
    DROP CONSTRAINT IF EXISTS member_join_source_check,
    DROP COLUMN IF EXISTS invited_by,
    DROP COLUMN IF EXISTS join_source_id,
    DROP COLUMN IF EXISTS join_source;
