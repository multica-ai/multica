-- ListLocalSyncedOpenGitHubPRsForOwner, which every owner-bound daemon polls,
-- wants a workspace's open/draft PRs synced without a GitHub App
-- (installation_id = 0). Without this index the planner intersected the
-- workspace's PRs with every open/draft PR on the platform, read in full from
-- idx_github_pull_request_open_draft (MUL-11712). The predicate must stay
-- identical to the query's. Keep this as the migration's only statement:
-- PostgreSQL rejects CREATE INDEX CONCURRENTLY inside a transaction.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_github_pull_request_local_open_workspace
    ON github_pull_request (workspace_id)
    WHERE installation_id = 0 AND state IN ('open', 'draft');
