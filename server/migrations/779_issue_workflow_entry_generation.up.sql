CREATE TABLE issue_workflow_entry (
    issue_id uuid PRIMARY KEY REFERENCES issue(id) ON DELETE CASCADE,
    revision bigint NOT NULL
);

CREATE FUNCTION record_issue_workflow_entry() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO issue_workflow_entry (issue_id, revision)
    VALUES (NEW.id, NEW.revision)
    ON CONFLICT (issue_id) DO UPDATE SET revision = EXCLUDED.revision;
    RETURN NEW;
END;
$$;

CREATE TRIGGER record_issue_workflow_entry
AFTER UPDATE OF status, project_id, assignee_type, assignee_id ON issue
FOR EACH ROW
WHEN ((OLD.status, OLD.project_id, OLD.assignee_type, OLD.assignee_id)
      IS DISTINCT FROM (NEW.status, NEW.project_id, NEW.assignee_type, NEW.assignee_id))
EXECUTE FUNCTION record_issue_workflow_entry();