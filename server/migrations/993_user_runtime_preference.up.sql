-- Workspace-scoped personal runtime preference for smart-runtime agents.
-- Relationships are intentionally FK-free; workspace, account, and runtime
-- teardown prune or clear rows explicitly in the application layer.
CREATE TABLE IF NOT EXISTS user_runtime_preference (
    workspace_id                UUID NOT NULL,
    user_id                     UUID NOT NULL,
    runtime_id                  UUID,
    model                       TEXT NOT NULL DEFAULT '',
    thinking_level              TEXT NOT NULL DEFAULT '',
    service_tier                TEXT NOT NULL DEFAULT '',
    max_concurrent_tasks        INTEGER NOT NULL DEFAULT 0,
    prioritize_over_recommended BOOLEAN NOT NULL DEFAULT FALSE,
    created_at                  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (max_concurrent_tasks = 0 OR (max_concurrent_tasks >= 1 AND max_concurrent_tasks <= 50))
);
