-- MUL-11518: bring databases that applied 842 before it dropped its backfill
-- in line with the current 842.
--
-- The original 842 added parks_agent as NOT NULL DEFAULT FALSE and rewrote
-- every backlog row to TRUE in the same transaction. 842 now adds the column
-- as nullable with no default: NULL keeps the legacy behavior (only backlog
-- parks), and readers resolve it as COALESCE(parks_agent, key = 'backlog').
-- On a database where the old 842 already ran, every row holds an explicit
-- value, so only the column constraints and the trigger function differ.
-- Where the current 842 ran, every statement below is a no-op.
--
-- DROP NOT NULL and DROP DEFAULT are catalog-only, but they need ACCESS
-- EXCLUSIVE on issue_status, which most issue reads and writes touch. Fail
-- fast and retry on the next run rather than queueing traffic behind a pending
-- lock, the same as 825.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue_status
    ALTER COLUMN parks_agent DROP NOT NULL,
    ALTER COLUMN parks_agent DROP DEFAULT;

-- Same body as the current 842.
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
