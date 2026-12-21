-- Chat topics: a chat can hold several threads of work, each with its own
-- per-chat number (T1, T2, ...), title and status. A message or wakeup belongs
-- to at most one topic; a message with no topic stays in the chat's general
-- stream. A turn on a topic resumes that topic's own agent session, recorded
-- here exactly like chat_session's resume pointer (session_id, runtime_id,
-- work_dir).
--
-- The topic session's history size is measured, not estimated: the agent
-- reports the context size (input + cache read + cache write tokens) of a
-- turn's first and last model calls. last_context_tokens is the last call of
-- the topic's latest turn; base_context_tokens is the first call of the first
-- turn of the current topic session, which is the agent's fixed setup plus
-- whatever the turn started with. Their difference is the session's history;
-- once it passes the chat's budget the claim starts a fresh session seeded
-- with the topic note (restarted_at records when).
--
-- merged_into_id names the topic this one was merged into; its number keeps
-- resolving to the target.
--
-- No foreign keys (repo rule): DeleteChatSession, workspace teardown and
-- system-agent deletion remove a session's topics, notes and revisions in the
-- same transaction as the session.
CREATE TABLE IF NOT EXISTS chat_topic (
    id UUID PRIMARY KEY,
    workspace_id UUID NOT NULL,
    chat_session_id UUID NOT NULL,
    number INTEGER NOT NULL,
    title TEXT NOT NULL CHECK (char_length(title) BETWEEN 1 AND 120),
    status TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'closed', 'merged')),
    merged_into_id UUID,
    session_id TEXT,
    runtime_id UUID,
    work_dir TEXT,
    last_context_tokens INTEGER,
    base_context_tokens INTEGER,
    restarted_at TIMESTAMPTZ,
    created_by_type TEXT NOT NULL,
    created_by_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_activity_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((status = 'merged') = (merged_into_id IS NOT NULL))
);

-- Indexes are built concurrently in 958 and 959.
