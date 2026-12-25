-- Project Workbench (MUL-11612): expand-only columns on project. No foreign
-- keys per Multica migration rules.
--
-- The runner sends each file as one implicit transaction, so the workbench
-- schema is split one table per file (953 project, 958 chat_session, 959 the new
-- chat_session_agent_state table, 960 and 961 autopilot). In a single file, a
-- busy autopilot would leave ACCESS EXCLUSIVE on project and chat_session
-- granted but uncommitted while the run waited, stalling every read of them.
--
-- Every new column is nullable or has a constant default, so the change is
-- metadata-only. Bound lock acquisition and execution so a busy table fails the
-- run fast and it retries, rather than parking a pending ACCESS EXCLUSIVE lock
-- in front of every project query.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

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
