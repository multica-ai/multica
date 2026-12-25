-- Agent reports waiting for the request they answer to finish (MUL-12028).
-- issue_notify_cursor holds one pending comment per issue, so two independent
-- requests on one issue overwrote each other's result. Here every request keeps
-- its own row: request_task_id is the run a person (or an automation) started,
-- which every handoff, retry and wakeup behind it traces back to. Rows are
-- deleted once delivered or dropped, so the table only holds work in flight.
-- owed_by_task_id is set for a run that ended without a comment: the platform
-- posts its final output as comment_id. reply_posted commits together with that
-- comment, so one that somebody deletes is never taken for one that is missing.
-- owed_by_task_id is cleared once the comment has been handled like any other.
CREATE TABLE IF NOT EXISTS issue_pending_report (
    issue_id        UUID        NOT NULL,
    comment_id      UUID        NOT NULL,
    workspace_id    UUID        NOT NULL,
    request_task_id UUID        NOT NULL,
    owed_by_task_id UUID,
    reply_posted    BOOLEAN     NOT NULL DEFAULT FALSE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (issue_id, comment_id)
);
