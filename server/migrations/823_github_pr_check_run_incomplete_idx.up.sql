-- MUL-11199: ListStaleUndecidedGitHubPRs asks whether a PR still has a check
-- run that is not completed. Almost every stored run is completed, so the
-- (pr_id, ordinal) index made each probe read all of a PR's runs, and the
-- planner sometimes chose to scan the whole table instead. This partial index
-- holds only the runs that are still queued or in progress.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_github_pull_request_check_run_incomplete ON github_pull_request_check_run (pr_id) WHERE status <> 'completed';
