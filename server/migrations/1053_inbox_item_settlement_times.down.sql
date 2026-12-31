ALTER TABLE inbox_item
    DROP COLUMN IF EXISTS result_at,
    DROP COLUMN IF EXISTS settled_at;
