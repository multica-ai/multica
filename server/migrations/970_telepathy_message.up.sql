-- Telepathy: a live run messages the person it works for without ending its
-- turn, and that person's reply goes back into the same run.
--
-- One row per message. The message itself is carried by an ordinary record
-- of the run's surface: an agent comment on the issue (comment_id) or an
-- assistant chat message with message_kind 'telepathy' (chat_message_id).
-- The reply is an ordinary member comment or user chat message as well
-- (reply_comment_id / reply_chat_message_id); this row records where it went.
--
--   source            'tool' (the CLI) or 'marker' (a marker line the daemon
--                     read in the run's output)
--   kind              'ask' (the agent wants something from the person) or
--                     'share' (it tells them something now; a reply is
--                     optional)
--   sensitive_reply   the agent asked for a value that should not stay in
--                     the visible history (a sign-in code)
--   wait_until        set while a `--wait` caller holds a request for the
--                     reply; a reply before then goes to that caller
--   reply_value       a sensitive reply's value, kept only until the run
--                     reads it; the visible record holds a placeholder
--   reply_delivery    'wait', 'run' (steered into the live turn) or
--                     'follow_up' (the run had ended; today's routing)
--
-- No foreign keys (repo rule): rows are deleted with their workspace, and a
-- carrier that no longer exists leaves a row nothing reads.
CREATE TABLE IF NOT EXISTS telepathy_message (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    task_id UUID NOT NULL,
    agent_id UUID NOT NULL,
    issue_id UUID,
    comment_id UUID,
    chat_session_id UUID,
    chat_message_id UUID,
    recipient_id UUID,
    source TEXT NOT NULL CHECK (source IN ('tool', 'marker')),
    kind TEXT NOT NULL DEFAULT 'ask' CHECK (kind IN ('ask', 'share')),
    sensitive_reply BOOLEAN NOT NULL DEFAULT false,
    wait_until TIMESTAMPTZ,
    reply_author_id UUID,
    reply_comment_id UUID,
    reply_chat_message_id UUID,
    reply_sensitive BOOLEAN NOT NULL DEFAULT false,
    reply_value TEXT,
    reply_delivery TEXT CHECK (reply_delivery IN ('wait', 'run', 'follow_up')),
    replied_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((comment_id IS NOT NULL) <> (chat_message_id IS NOT NULL))
);
