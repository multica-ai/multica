ALTER TABLE autopilot
    DROP CONSTRAINT IF EXISTS autopilot_execution_mode_check;

UPDATE autopilot
SET execution_mode = 'run_only'
WHERE execution_mode = 'chat_turn';

ALTER TABLE autopilot
    ADD CONSTRAINT autopilot_execution_mode_check
        CHECK (execution_mode IN ('create_issue', 'run_only'));

ALTER TABLE autopilot
    DROP COLUMN IF EXISTS target_chat_session_id;

DROP TABLE IF EXISTS chat_session_agent_state;

ALTER TABLE chat_session
    DROP COLUMN IF EXISTS is_project_main;

ALTER TABLE project
    DROP COLUMN IF EXISTS checkin_last_resources_hash,
    DROP COLUMN IF EXISTS checkin_last_overview_hash,
    DROP COLUMN IF EXISTS checkin_last_activity_at,
    DROP COLUMN IF EXISTS checkin_next_at,
    DROP COLUMN IF EXISTS checkin_last_silent_task_id,
    DROP COLUMN IF EXISTS checkin_last_task_id,
    DROP COLUMN IF EXISTS checkin_last_note,
    DROP COLUMN IF EXISTS checkin_last_outcome,
    DROP COLUMN IF EXISTS checkin_last_checked_at,
    DROP COLUMN IF EXISTS checkin_paused_reason,
    DROP COLUMN IF EXISTS checkin_interval_seconds,
    DROP COLUMN IF EXISTS checkin_enabled,
    DROP COLUMN IF EXISTS resources_updated_at,
    DROP COLUMN IF EXISTS overview_updated_at,
    DROP COLUMN IF EXISTS description_revision,
    DROP COLUMN IF EXISTS chat_session_id,
    DROP COLUMN IF EXISTS lead_agent_id;
