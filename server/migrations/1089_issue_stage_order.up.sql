-- Only siblings in a manually ordered stage need slots. Keep them off
-- issue so a move cannot touch board position, revision or activity.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

CREATE TABLE IF NOT EXISTS issue_stage_order (
    issue_id uuid PRIMARY KEY,
    slot integer NOT NULL
);

-- Membership lives on issue. Forget a slot even if a legacy writer detaches
-- a child and later restores exactly the same parent and stage.
CREATE OR REPLACE FUNCTION forget_issue_stage_order() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' OR OLD.parent_issue_id IS DISTINCT FROM NEW.parent_issue_id
                        OR OLD.stage IS DISTINCT FROM NEW.stage THEN
        DELETE FROM issue_stage_order WHERE issue_id = OLD.id;
    END IF;
    RETURN NULL;
END $$;

DROP TRIGGER IF EXISTS issue_stage_order_reset ON issue;
CREATE TRIGGER issue_stage_order_reset
AFTER DELETE OR UPDATE OF parent_issue_id, stage ON issue
FOR EACH ROW WHEN (OLD.stage IS NOT NULL)
EXECUTE FUNCTION forget_issue_stage_order();
