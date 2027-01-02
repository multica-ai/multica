ALTER TABLE github_pr_review_delivery
    ADD COLUMN IF NOT EXISTS dispatch_state text NOT NULL DEFAULT 'skipped' CHECK (dispatch_state IN ('pending', 'dispatched', 'skipped')),
    ADD COLUMN IF NOT EXISTS triggered_task_id uuid;

CREATE TABLE IF NOT EXISTS github_pr_review_wakeup_state (
    issue_id uuid NOT NULL,
    pull_request_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    consecutive_rounds integer NOT NULL DEFAULT 0,
    active_round_review_id bigint,
    last_triggered_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (issue_id, pull_request_id)
);
