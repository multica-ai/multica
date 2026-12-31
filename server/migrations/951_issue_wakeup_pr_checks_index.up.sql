-- MUL-11645: the checks-watched sweep (ListStaleChecksWatchedGitHubPRs) looks
-- for the few enabled "wake when checks finish" rules every minute. Nothing
-- indexes issue_wakeup by condition, so it walked every enabled rule through
-- issue_wakeup_due_idx and parsed each condition. This partial index holds
-- only those rules. Its predicate must stay identical to the query's WHERE
-- clause.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_wakeup_pr_checks_issue
    ON issue_wakeup (issue_id)
    WHERE enabled
      AND (condition->>'type') = 'pull_request'
      AND (condition->>'event') = 'checks_finished';
