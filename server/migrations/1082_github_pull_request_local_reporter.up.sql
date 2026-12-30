-- For a pull request that no GitHub App covers (installation_id = 0): the
-- member whose daemon or manual link last wrote it, and the last commit that
-- member reported as merged (NULL until they do). Daemon GC accepts such a row
-- as proof of a merge only for that member, and only while the commit still
-- equals head_sha: a server that predates these columns can rewrite the state
-- and head_sha for another member without touching them. Both are NULL on App
-- rows and on rows written before this migration, which GC then does not use.
ALTER TABLE github_pull_request
    ADD COLUMN IF NOT EXISTS local_reporter_id UUID,
    ADD COLUMN IF NOT EXISTS local_merged_head_sha TEXT;
