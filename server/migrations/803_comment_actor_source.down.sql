ALTER TABLE comment
    DROP COLUMN IF EXISTS actor_source_label,
    DROP COLUMN IF EXISTS actor_source;
