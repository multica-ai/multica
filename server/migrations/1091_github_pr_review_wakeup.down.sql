DROP TABLE IF EXISTS github_pr_review_wakeup_state;

ALTER TABLE github_pr_review_delivery
    DROP COLUMN IF EXISTS triggered_task_id,
    DROP COLUMN IF EXISTS dispatch_state;
