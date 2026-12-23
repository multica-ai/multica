-- Agent reports waiting for the request they answer to finish (MUL-12028).
-- issue_notify_cursor holds one pending comment per issue, so two independent
-- requests on one issue overwrote each other's result. Here every request keeps
-- its own row: request_task_id is the run a person (or an automation) started,
-- which every handoff, retry and wakeup behind it traces back to. Rows are
-- deleted once delivered or dropped, so the table only holds work in flight.
-- owed_by_task_id is set while the comment does not exist yet: that run ended
-- without one, and the platform still has to post its final output as comment_id.
CREATE TABLE IF NOT EXISTS issue_pending_report (
    issue_id        UUID        NOT NULL,
    comment_id      UUID        NOT NULL,
    workspace_id    UUID        NOT NULL,
    request_task_id UUID        NOT NULL,
    owed_by_task_id UUID,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (issue_id, comment_id)
);
