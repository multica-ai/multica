SET LOCAL lock_timeout='2s';
ALTER TABLE notebook_preference ADD COLUMN runtime_ids uuid[] NOT NULL DEFAULT '{}';
