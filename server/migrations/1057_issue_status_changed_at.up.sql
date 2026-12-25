-- When an issue's status last changed (MUL-11217). A parent that waits for
-- delivery compares it with the start of a sub-issue's last run: a status from
-- before a failed run says how the round before ended, a later one was set by
-- someone who saw that run fail. Recorded changes cannot answer this: they are
-- deleted after a while and only written for parents that read delivery.
--
-- now() is evaluated once for the existing rows, so the table is not rewritten.
-- They read as changed when this ran, which trusts the status of an issue whose
-- last run is older and still notices later runs that fail.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue ADD COLUMN IF NOT EXISTS status_changed_at timestamptz NOT NULL DEFAULT now();

CREATE OR REPLACE FUNCTION set_issue_status_changed_at() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 NEW.status_changed_at := clock_timestamp();
 RETURN NEW;
END $$;

DROP TRIGGER IF EXISTS issue_status_changed_at ON issue;
CREATE TRIGGER issue_status_changed_at BEFORE UPDATE OF status ON issue FOR EACH ROW
 WHEN (OLD.status IS DISTINCT FROM NEW.status)
 EXECUTE FUNCTION set_issue_status_changed_at();
