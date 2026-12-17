-- Per-task tool-read attribution (token optimization): which CLI read command
-- returned how many bytes, whether it was truncated, and how long it took.
-- Metadata only — response bodies never leave the task machine. No foreign
-- keys (repo rule): issue deletion and workspace teardown remove these rows in
-- application code (issue_id is copied from the task so issue deletion can
-- find them after the legacy task cascade).
CREATE TABLE IF NOT EXISTS task_tool_read (
    id           BIGSERIAL PRIMARY KEY,
    task_id      UUID NOT NULL,
    workspace_id UUID NOT NULL,
    issue_id     UUID,
    command      TEXT NOT NULL,
    args_digest  TEXT NOT NULL DEFAULT '',
    result_bytes BIGINT NOT NULL DEFAULT 0,
    truncated    BOOLEAN NOT NULL DEFAULT false,
    duration_ms  BIGINT NOT NULL DEFAULT 0,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
