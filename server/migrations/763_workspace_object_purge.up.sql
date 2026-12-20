-- One row per deleted workspace whose stored objects (everything under
-- "workspaces/<workspace_id>/") still need to be purged. Written in the
-- workspace delete transaction and settled by the purge worker, so a crash or
-- a failed object-storage call after the commit is retried instead of leaving
-- the objects behind.
CREATE TABLE workspace_object_purge (
    workspace_id UUID PRIMARY KEY,
    passes_done SMALLINT NOT NULL DEFAULT 0,
    lease_token UUID,
    lease_expires_at TIMESTAMPTZ,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts INTEGER NOT NULL DEFAULT 0,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
