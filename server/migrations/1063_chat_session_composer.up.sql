-- Chat composer session controls (MUL-12063): per-session permission mode,
-- latest reported context-token footprint, and the agent runtime's built-in
-- slash-command catalog. All additive columns on chat_session: nullable (or
-- '' default) with no backfill and no foreign keys. Empty permission_mode
-- preserves the historical always-bypass behavior for existing rows.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_session
    ADD COLUMN IF NOT EXISTS permission_mode TEXT NOT NULL DEFAULT '' CHECK (permission_mode IN ('', 'default', 'accept_edits', 'plan', 'bypass_permissions')),
    ADD COLUMN IF NOT EXISTS context_tokens BIGINT,
    ADD COLUMN IF NOT EXISTS available_commands JSONB;
