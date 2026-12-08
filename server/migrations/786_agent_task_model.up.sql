-- A model chosen for one run, overriding the agent's own model for that task
-- only. Kept outside agent_task_queue for the same reason as
-- task_supplement_capability: older builds SELECT * from that table, so a new
-- column there would break a server rollback. No foreign keys: task, issue and
-- workspace teardown delete these rows in application code.
CREATE TABLE agent_task_model (
    task_id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    issue_id UUID,
    model TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
