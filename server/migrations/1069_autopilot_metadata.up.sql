-- Custom key-value metadata on autopilots, used to filter and group them.
-- Same contract as issue.metadata (105): the handler enforces the key format,
-- key count and primitive values; these CHECKs guard direct SQL writes.
ALTER TABLE autopilot
    ADD COLUMN IF NOT EXISTS metadata JSONB NOT NULL DEFAULT '{}'::jsonb
        CONSTRAINT autopilot_metadata_is_object CHECK (jsonb_typeof(metadata) = 'object')
        CONSTRAINT autopilot_metadata_size_limit CHECK (pg_column_size(metadata) <= 8192);
