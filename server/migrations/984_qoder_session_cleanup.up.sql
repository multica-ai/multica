-- Outbox for Qoder Cloud Agents session cleanup.
--
-- Deleting a Multica chat or issue removes the rows that map it to Qoder
-- sessions, so the remote sessions must be collected before that delete and
-- archived afterwards by the server, never inside the delete transaction.
-- A row is a durable, idempotent request to archive (or later delete) one
-- remote session; the Qoder supervisor drains it with retries.
CREATE TABLE IF NOT EXISTS qoder_session_cleanup (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id    UUID NOT NULL,
    session_id      TEXT NOT NULL,
    action          TEXT NOT NULL DEFAULT 'archive'
                    CHECK (action IN ('archive', 'delete')),
    reason          TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'pending'
                    CHECK (status IN ('pending', 'in_progress', 'done', 'failed', 'skipped')),
    attempts        INTEGER NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- Machine-readable classification only; remote response bodies are never stored.
    last_error_code TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at    TIMESTAMPTZ
);
