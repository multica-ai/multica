-- Project Workbench (MUL-11612): per-agent session state for a chat. A new
-- table locks nothing that already exists. Split out of 953; databases that
-- ran the earlier combined 953 already have it. No foreign keys per Multica
-- migration rules.
CREATE TABLE IF NOT EXISTS chat_session_agent_state (
    chat_session_id UUID NOT NULL,
    agent_id        UUID NOT NULL,
    runtime_id      UUID,
    session_id      TEXT,
    work_dir        TEXT,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (chat_session_id, agent_id)
);
