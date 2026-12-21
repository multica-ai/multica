-- Reverses only the project columns; 958-961 own the chat_session,
-- chat_session_agent_state and autopilot changes and run their downs first.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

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
