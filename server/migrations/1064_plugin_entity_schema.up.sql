-- Plugin entity schemas: host-managed structured data owned by one plugin
-- installation. The physical data tables are created at install time by the
-- host from the consented manifest, never from plugin-supplied SQL. No foreign
-- keys or cascades by repository policy; cleanup lives in application code.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

CREATE TABLE IF NOT EXISTS plugin_entity_schema (
    installation_id UUID NOT NULL,
    entity_key TEXT NOT NULL,
    fields JSONB NOT NULL,
    schema_digest TEXT NOT NULL,
    table_name TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (installation_id, entity_key)
);
