-- Append-only history of an intent: creation, status changes and edits. The
-- intent detail timeline reads it beside the movements of its issues.
--
-- No foreign keys (repo rule): intent deletion and workspace teardown delete
-- these rows in application code.
CREATE TABLE IF NOT EXISTS intent_event (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    intent_id    UUID NOT NULL,
    workspace_id UUID NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('created', 'status_changed', 'updated')),
    from_status  TEXT,
    to_status    TEXT,
    actor_type   TEXT NOT NULL CHECK (actor_type IN ('member', 'agent')),
    actor_id     UUID NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
