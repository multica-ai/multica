-- MUL-11564: idx_github_pull_request_workspace is a leading prefix of the
-- unique key (workspace_id, repo_owner, repo_name, pr_number), which serves
-- every lookup this index served.
DROP INDEX CONCURRENTLY IF EXISTS idx_github_pull_request_workspace;
