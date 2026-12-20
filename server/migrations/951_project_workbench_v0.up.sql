-- Project Workbench V0 (MUL-11612):
-- Expand-only schema additions keeping all legacy Project / Chat / Autopilot
-- paths 100% backward compatible. No foreign keys per Multica migration rules.

ALTER TABLE project
    ADD COLUMN IF NOT EXISTS lead_agent_id UUID,
    ADD COLUMN IF NOT EXISTS chat_session_id UUID,
    ADD COLUMN IF NOT EXISTS description_revision BIGINT NOT NULL DEFAULT 0;

ALTER TABLE chat_session
    ADD COLUMN IF NOT EXISTS is_project_main BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE IF NOT EXISTS chat_session_agent_state (
    chat_session_id UUID NOT NULL,
    agent_id        UUID NOT NULL,
    runtime_id      UUID,
    session_id      TEXT,
    work_dir        TEXT,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (chat_session_id, agent_id)
);

CREATE TABLE IF NOT EXISTS project_flowback_event (
    id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id     UUID NOT NULL,
    project_id       UUID NOT NULL,
    issue_id         UUID NOT NULL,
    issue_identifier TEXT NOT NULL DEFAULT '',
    issue_title      TEXT NOT NULL DEFAULT '',
    old_status       TEXT NOT NULL,
    new_status       TEXT NOT NULL,
    actor_type       TEXT NOT NULL DEFAULT '',
    actor_id         UUID,
    source_task_id   UUID,
    flowback_depth   INT NOT NULL DEFAULT 0,
    processed_at     TIMESTAMPTZ,
    task_id          UUID,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE autopilot
    ADD COLUMN IF NOT EXISTS target_chat_session_id UUID;

ALTER TABLE autopilot
    DROP CONSTRAINT IF EXISTS autopilot_execution_mode_check;

ALTER TABLE autopilot
    ADD CONSTRAINT autopilot_execution_mode_check
        CHECK (execution_mode IN ('create_issue', 'run_only', 'chat_turn'));
