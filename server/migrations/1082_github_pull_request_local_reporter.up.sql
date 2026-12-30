-- The member whose daemon or manual link last wrote a pull request that no
-- GitHub App covers (installation_id = 0). Daemon GC accepts such a row as
-- proof of a merge only for that member. NULL on App rows and on rows written
-- before this column, which GC then does not use.
ALTER TABLE github_pull_request
    ADD COLUMN IF NOT EXISTS local_reporter_id UUID;
