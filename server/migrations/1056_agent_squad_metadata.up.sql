-- Custom key-value metadata on agents and squads, used to filter and group
-- them. Same contract as autopilot.metadata (1055).
ALTER TABLE agent
    ADD COLUMN IF NOT EXISTS metadata JSONB NOT NULL DEFAULT '{}'::jsonb
        CONSTRAINT agent_metadata_is_object CHECK (jsonb_typeof(metadata) = 'object')
        CONSTRAINT agent_metadata_size_limit CHECK (pg_column_size(metadata) <= 8192);

ALTER TABLE squad
    ADD COLUMN IF NOT EXISTS metadata JSONB NOT NULL DEFAULT '{}'::jsonb
        CONSTRAINT squad_metadata_is_object CHECK (jsonb_typeof(metadata) = 'object')
        CONSTRAINT squad_metadata_size_limit CHECK (pg_column_size(metadata) <= 8192);
