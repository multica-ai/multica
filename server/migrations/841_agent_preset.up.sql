-- Agent presets: named, reusable layers of agent settings.
--
-- A preset holds a small settings document (model, thinking level,
-- instructions, launch arguments) and may extend one parent preset. An agent
-- binds at most one base preset, which it inherits from, and any number of run
-- presets, which an issue or a chat session may select for one run of that
-- agent. The claim path resolves base chain, then the agent's own settings,
-- then the selected run preset.
--
-- No foreign keys (repo rule): presets, bindings and selections are cleaned up
-- in application code when a preset, agent, issue, chat session or workspace
-- goes away.
CREATE TABLE IF NOT EXISTS agent_preset (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id UUID NOT NULL,
    name         TEXT NOT NULL,
    description  TEXT NOT NULL DEFAULT '',
    parent_id    UUID,
    settings     JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_by   UUID,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- kind = 'base': the preset the agent inherits from (at most one per agent,
-- enforced in the handler's replace-all write).
-- kind = 'run': a preset an issue or chat session may select for this agent.
CREATE TABLE IF NOT EXISTS agent_preset_binding (
    agent_id     UUID NOT NULL,
    preset_id    UUID NOT NULL,
    kind         TEXT NOT NULL CHECK (kind IN ('base', 'run')),
    workspace_id UUID NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (agent_id, kind, preset_id)
);

CREATE TABLE IF NOT EXISTS issue_run_preset (
    issue_id     UUID PRIMARY KEY,
    workspace_id UUID NOT NULL,
    preset_id    UUID NOT NULL,
    set_by       UUID,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS chat_session_run_preset (
    chat_session_id UUID PRIMARY KEY,
    workspace_id    UUID NOT NULL,
    preset_id       UUID NOT NULL,
    set_by          UUID,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
