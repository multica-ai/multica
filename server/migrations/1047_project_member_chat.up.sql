SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

-- Each member talks to their own Lead Agent in a project (MUL-12129). The chat
-- a project already had, with its lead and check-in, stays on the project row
-- and keeps belonging to the person who created it: nothing is copied, so a
-- server from before this migration cannot run the same check-in twice, and a
-- rollback loses nothing. Every other member gets one row here.
--
-- Never backfill this table. An archived chat or a withdrawn group discussion
-- must not become somebody's project chat without them choosing a lead.
--
-- No foreign keys (repo rule): project, chat and workspace deletion remove the
-- rows in application code.
--
-- lead_agent_id, chat_session_id and the checkin_* columns mean what they mean
-- on project.
CREATE TABLE IF NOT EXISTS project_member_chat (
    project_id                   UUID NOT NULL,
    user_id                      UUID NOT NULL,
    workspace_id                 UUID NOT NULL,
    lead_agent_id                UUID,
    chat_session_id              UUID NOT NULL,
    checkin_enabled              BOOLEAN NOT NULL DEFAULT FALSE,
    checkin_interval_seconds     INTEGER NOT NULL DEFAULT 14400,
    checkin_paused_reason        TEXT,
    checkin_last_checked_at      TIMESTAMPTZ,
    checkin_last_outcome         TEXT,
    checkin_last_note            TEXT,
    checkin_last_task_id         UUID,
    checkin_last_silent_task_id  UUID,
    checkin_next_at              TIMESTAMPTZ,
    checkin_last_activity_at     TIMESTAMPTZ,
    checkin_last_overview_hash   TEXT,
    checkin_last_resources_hash  TEXT,
    checkin_quiet_hours          JSONB,
    checkin_instructions         TEXT,
    checkin_daily_time           JSONB,
    created_at                   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (project_id, user_id),
    UNIQUE (chat_session_id)
);
