-- One platform-armed 'forward' rule per issue: the reviewer is woken exactly
-- once when the assignee's run ends. Built concurrently because issue_wakeup is
-- written on every card the platform watches.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS issue_wakeup_review_forward_idx ON issue_wakeup (issue_id) WHERE review_watch='forward';