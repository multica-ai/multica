-- Auxiliary (assist) LLM calls — chat auto-titling and quick-action
-- suggestions — are metered separately from agent-run task_usage: they are
-- server-internal calls with no agent task of their own, but they still spend
-- upstream tokens. Metadata only; prompt and completion text are never stored.
-- No foreign keys (repo rule): workspace teardown removes these rows in
-- application code (workspace_delete.sql).
CREATE TABLE IF NOT EXISTS assist_llm_usage (
    id                 BIGSERIAL PRIMARY KEY,
    workspace_id       UUID NOT NULL,
    purpose            TEXT NOT NULL,
    chat_session_id    UUID,
    task_id            UUID,
    provider           TEXT NOT NULL DEFAULT '',
    model              TEXT NOT NULL DEFAULT '',
    input_tokens       BIGINT NOT NULL DEFAULT 0,
    output_tokens      BIGINT NOT NULL DEFAULT 0,
    cache_read_tokens  BIGINT NOT NULL DEFAULT 0,
    cache_write_tokens BIGINT NOT NULL DEFAULT 0,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
