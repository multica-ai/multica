DROP TRIGGER IF EXISTS trg_issue_status_parks_agent_disabled_at ON issue_status;
DROP FUNCTION IF EXISTS stamp_issue_status_parks_agent_disabled_at();

ALTER TABLE issue_status
    DROP COLUMN IF EXISTS parks_agent_disabled_at,
    DROP COLUMN IF EXISTS parks_agent;
