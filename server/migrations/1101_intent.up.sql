-- Intents: the outcomes a workspace is working toward. Each has a title (the
-- outcome), a measure (how the team will know it is met), a status, an owner
-- and an optional target date and parent intent. Issues hang under intents
-- through issue_intent. Gated by the intents_v1 feature flag.
--
-- No foreign keys (repo rule): intent deletion and workspace teardown delete
-- the dependent rows in application code.
CREATE TABLE IF NOT EXISTS intent (
    id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id      UUID NOT NULL,
    title             TEXT NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
    measure           TEXT NOT NULL DEFAULT '' CHECK (char_length(measure) <= 2000),
    status            TEXT NOT NULL DEFAULT 'on_track'
        CHECK (status IN ('on_track', 'at_risk', 'stuck', 'met', 'paused')),
    status_changed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    owner_id          UUID,
    target_date       DATE,
    parent_intent_id  UUID,
    position          DOUBLE PRECISION NOT NULL DEFAULT 0,
    created_by_type   TEXT NOT NULL CHECK (created_by_type IN ('member', 'agent')),
    created_by_id     UUID NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (parent_intent_id IS DISTINCT FROM id)
);
