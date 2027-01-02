CREATE TABLE github_pr_review_delivery (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    issue_id uuid NOT NULL,
    pull_request_id uuid NOT NULL,
    event_type text NOT NULL CHECK (event_type IN ('pull_request_review', 'pull_request_review_comment')),
    github_event_id bigint NOT NULL,
    comment_id uuid NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
