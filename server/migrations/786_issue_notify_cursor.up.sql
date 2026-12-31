-- Tracks per-issue agent turn notification settlement (MUL-10815).
-- Avoids adding columns or indexes to the hot comment table; one small row per
-- issue holds the last settled comment cursor and the oldest unsettled agent
-- comment timestamp for the max-silence sweeper.
CREATE TABLE IF NOT EXISTS issue_notify_cursor (
    issue_id                UUID PRIMARY KEY,
    workspace_id            UUID NOT NULL,
    last_settled_comment_id UUID,
    settled_at              TIMESTAMPTZ,
    pending_since           TIMESTAMPTZ,
    pending_comment_id      UUID,
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now()
);
