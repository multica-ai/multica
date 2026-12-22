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
-- parks_agent is nullable on purpose, so adding it rewrites no rows. NULL means
-- the status was never configured and keeps the legacy behavior: only backlog
-- parks. Readers resolve it as COALESCE(parks_agent, key = 'backlog'), so
-- existing workspaces keep backlog parked without a backfill. New workspaces
-- and new statuses store an explicit value in application code. Migration 853
-- normalizes databases that applied this migration before it was changed.
--
-- Every statement here is catalog-only, but ALTER TABLE needs ACCESS EXCLUSIVE
-- on issue_status, which most issue reads and writes touch. Fail fast and
-- retry on the next run rather than queueing traffic behind a pending lock,
-- the same as 825.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue_status
    ADD COLUMN IF NOT EXISTS parks_agent BOOLEAN,
    ADD COLUMN IF NOT EXISTS parks_agent_disabled_at TIMESTAMPTZ;

CREATE OR REPLACE FUNCTION stamp_issue_status_parks_agent_disabled_at()
RETURNS TRIGGER AS $$
BEGIN
    -- Compare effective values: NULL is the legacy default, parked only for
    -- backlog, so turning auto-start on for a never-configured backlog still
    -- counts as switching parking off.
    IF COALESCE(OLD.parks_agent, OLD.key = 'backlog')
       AND NOT COALESCE(NEW.parks_agent, NEW.key = 'backlog') THEN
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
            ),
            COALESCE(
                (
                    SELECT MAX(w.next_fire_at)
                    FROM issue_wakeup w
                    JOIN issue i ON i.id = w.issue_id
                    WHERE i.workspace_id = NEW.workspace_id
                      AND i.status = NEW.key
                      AND w.system_rule = 'blockers_done'
                      AND w.next_fire_at IS NOT NULL
                ),
                clock_timestamp()
            )
        );
        -- Disarm blockers_done wakeups whose blockers already finished while
        -- this status was parked so turning auto-start on never retroactively
        -- starts issues for pre-toggle unblocks even if the scheduler had not
        -- run yet. Issues still blocked keep their armed rule and will start
        -- once their remaining blockers finish after this toggle.
        UPDATE issue_wakeup_receipt r
        SET processed_at = clock_timestamp()
        FROM issue_wakeup w
        JOIN issue i ON i.id = w.issue_id
        WHERE r.wakeup_id = w.id
          AND r.processed_at IS NULL
          AND i.workspace_id = NEW.workspace_id
          AND i.status = NEW.key
          AND w.system_rule = 'blockers_done'
          AND NOT issue_has_open_blockers(i.workspace_id, i.id);

        UPDATE issue_wakeup w
        SET condition_state = '',
            next_fire_at = NULL,
            updated_at = clock_timestamp()
        FROM issue i
        WHERE w.issue_id = i.id
          AND i.workspace_id = NEW.workspace_id
          AND i.status = NEW.key
          AND w.system_rule = 'blockers_done'
          AND w.next_fire_at IS NOT NULL
          AND NOT issue_has_open_blockers(i.workspace_id, i.id);
    ELSIF COALESCE(NEW.parks_agent, NEW.key = 'backlog') THEN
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
