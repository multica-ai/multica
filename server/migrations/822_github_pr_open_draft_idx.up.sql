-- MUL-11199: the PR snapshot sweeps only look at open and draft PRs, a small
-- fraction of github_pull_request. Without an index on state they either scan
-- the whole table or, for ListStaleUndecidedGitHubPRs, start from every linked
-- PR and fetch each row by primary key, mostly to discard merged and closed
-- ones. This partial index answers "which rows are open or draft" directly.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_github_pull_request_open_draft ON github_pull_request (id) WHERE state IN ('open', 'draft');
