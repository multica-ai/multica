-- Per-status agent auto-start / parking configuration (MUL-11419).
--
-- parks_agent = TRUE marks a status as a "parking lot": assigning an agent or
-- squad does not automatically enqueue a run until the issue moves out of a
-- parked status (or is explicitly mentioned / manually triggered).
--
-- parks_agent_disabled_at records the latest instant parks_agent flipped from
-- TRUE to FALSE (at or after any pre-existing unsettled delegated-failure
-- recovery signal on issues sitting in this status) so background recovery
-- sweeps never retroactively trigger issues solely because an admin enabled
-- auto-start.
--
-- Existing workspaces keep their legacy backlog parking semantics via backfill.
-- New workspaces seed backlog with parks_agent = FALSE in application code.
ALTER TABLE issue_status
    ADD COLUMN IF NOT EXISTS parks_agent BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS parks_agent_disabled_at TIMESTAMPTZ;

UPDATE issue_status
SET parks_agent = TRUE
WHERE key = 'backlog'
  AND NOT parks_agent;

CREATE OR REPLACE FUNCTION stamp_issue_status_parks_agent_disabled_at()
RETURNS TRIGGER AS $$
BEGIN
    IF OLD.parks_agent AND NOT NEW.parks_agent THEN
        NEW.parks_agent_disabled_at := GREATEST(
            clock_timestamp(),
            COALESCE(
                (
                    SELECT MAX(c.created_at)
                    FROM comment c
                    JOIN issue i ON i.id = c.issue_id
                    WHERE i.workspace_id = NEW.workspace_id
                      AND i.status = NEW.key
                      AND c.author_type = 'system'
                      AND c.type = 'progress_update'
                      AND c.recovery_settled_at IS NULL
                ),
                clock_timestamp()
            )
        );
    ELSIF NEW.parks_agent THEN
        NEW.parks_agent_disabled_at := NULL;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_issue_status_parks_agent_disabled_at ON issue_status;
CREATE TRIGGER trg_issue_status_parks_agent_disabled_at
    BEFORE UPDATE OF parks_agent ON issue_status
    FOR EACH ROW
    EXECUTE FUNCTION stamp_issue_status_parks_agent_disabled_at();
