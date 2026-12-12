ALTER TABLE google_drive_run_publication ADD COLUMN run_number BIGINT;

WITH numbered AS (
    SELECT publication.run_id, row_number() OVER (
        PARTITION BY publication.workspace_id, publication.project_id, publication.issue_id
        ORDER BY COALESCE(task.created_at, publication.updated_at), publication.run_id
    ) AS run_number
    FROM google_drive_run_publication AS publication
    LEFT JOIN agent_task_queue AS task ON task.id = publication.run_id
)
UPDATE google_drive_run_publication AS publication
SET run_number = numbered.run_number
FROM numbered
WHERE publication.run_id = numbered.run_id;

ALTER TABLE google_drive_run_publication
    ALTER COLUMN run_number SET NOT NULL,
    ADD UNIQUE (workspace_id, project_id, issue_id, run_number);

CREATE FUNCTION assign_google_drive_run_number() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    -- Allocate one number at a time per issue, including parallel Squad uploads.
    PERFORM pg_advisory_xact_lock(hashtextextended('google-drive-run:' || NEW.issue_id::text, 0));
    SELECT COALESCE(MAX(run_number), 0) + 1 INTO NEW.run_number
    FROM google_drive_run_publication
    WHERE workspace_id = NEW.workspace_id
        AND project_id = NEW.project_id
        AND issue_id = NEW.issue_id;
    RETURN NEW;
END;
$$;

CREATE TRIGGER google_drive_assign_run_number
BEFORE INSERT ON google_drive_run_publication
FOR EACH ROW EXECUTE FUNCTION assign_google_drive_run_number();
