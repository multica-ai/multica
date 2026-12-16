-- Wakeup callbacks: a single-use credential that lets something outside an
-- agent run report that the work a wakeup waits for has ended. A rule with a
-- callback condition (issue_wakeup or chat_wakeup) gets one row here when it
-- is created; the bearer token is returned once and only its SHA-256 is kept.
--
-- POST /api/wakeups/callback with the token stores the reported outcome and
-- marks the row used, so a replayed call is refused. The credential expires
-- with its rule: once the rule has ended (fired, timed out, disabled,
-- cancelled or deleted) the callback is refused as well.
--
-- wakeup_kind names the table wakeup_id points into. No foreign keys (repo
-- rule): a callback whose rule is gone is refused and swept with old rows.
CREATE TABLE IF NOT EXISTS wakeup_callback (
    id UUID PRIMARY KEY,
    workspace_id UUID NOT NULL,
    wakeup_kind TEXT NOT NULL CHECK (wakeup_kind IN ('issue', 'chat')),
    wakeup_id UUID NOT NULL,
    token_hash BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    used_at TIMESTAMPTZ,
    outcome JSONB
);

-- The token index is built concurrently in 834.
