-- MUL-11203: the merge webhook (ListConflictWatchedGitHubPRNumbersInRepo) and
-- the conflict sweep (ListStaleConflictWatchedGitHubPRs) look for the few
-- enabled "wake on merge conflict" rules. Nothing indexes issue_wakeup by
-- condition, so they walk every enabled rule through issue_wakeup_due_idx and
-- parse each condition. This partial index holds only those rules. Its
-- predicate must stay identical to the WHERE clause of both queries.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_wakeup_pr_conflicts_issue
    ON issue_wakeup (issue_id)
    WHERE enabled
      AND (condition->>'type') = 'pull_request'
      AND (condition->>'event') = 'conflicts';
