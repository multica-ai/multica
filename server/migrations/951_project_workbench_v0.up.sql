-- Project Workbench V0 (MUL-11612):
-- Expand-only schema additions keeping all legacy Project / Chat / Autopilot
-- paths 100% backward compatible. No foreign keys per Multica migration rules.

ALTER TABLE project
    ADD COLUMN IF NOT EXISTS lead_agent_id UUID,
    ADD COLUMN IF NOT EXISTS chat_session_id UUID,
    ADD COLUMN IF NOT EXISTS description_revision BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS overview_updated_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS resources_updated_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS checkin_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS checkin_interval_seconds INT NOT NULL DEFAULT 14400,
    ADD COLUMN IF NOT EXISTS checkin_paused_reason TEXT,
    ADD COLUMN IF NOT EXISTS checkin_last_checked_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS checkin_last_outcome TEXT,
    ADD COLUMN IF NOT EXISTS checkin_last_note TEXT,
    ADD COLUMN IF NOT EXISTS checkin_last_task_id UUID,
    ADD COLUMN IF NOT EXISTS checkin_last_silent_task_id UUID,
    ADD COLUMN IF NOT EXISTS checkin_next_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS checkin_last_activity_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS checkin_last_overview_hash TEXT,
    ADD COLUMN IF NOT EXISTS checkin_last_resources_hash TEXT;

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

ALTER TABLE autopilot
    ADD COLUMN IF NOT EXISTS target_chat_session_id UUID;

ALTER TABLE autopilot
    DROP CONSTRAINT IF EXISTS autopilot_execution_mode_check;

ALTER TABLE autopilot
    ADD CONSTRAINT autopilot_execution_mode_check
        CHECK (execution_mode IN ('create_issue', 'run_only', 'chat_turn'));
