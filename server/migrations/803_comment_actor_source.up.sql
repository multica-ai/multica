ALTER TABLE comment
    ADD COLUMN IF NOT EXISTS actor_source TEXT,
    ADD COLUMN IF NOT EXISTS actor_source_label TEXT;
