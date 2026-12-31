ALTER TABLE github_pull_request
    DROP COLUMN IF EXISTS local_merged_head_sha,
    DROP COLUMN IF EXISTS local_reporter_id;
