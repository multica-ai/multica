-- One row per unfinished task CLI post. Completing a run can reserve a
-- draft. Saving the comment (by either writer) leaves only its revision
-- until each recipient has a delivery obligation or a terminal outcome.
CREATE TABLE IF NOT EXISTS task_comment_delivery (
    comment_id UUID PRIMARY KEY,
    workspace_id UUID NOT NULL,
    issue_id UUID NOT NULL,
    task_id UUID NOT NULL,
    parent_id UUID,
    draft TEXT,
    comment_revision BIGINT,
    confirmed BOOLEAN NOT NULL DEFAULT FALSE,
    next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK ((draft IS NULL) <> (comment_revision IS NULL))
);
