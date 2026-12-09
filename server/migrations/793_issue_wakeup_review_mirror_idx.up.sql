-- One platform-armed 'mirror' rule per issue: the assignee is woken exactly
-- once when the reviewer comments. Built concurrently for the same reason as 792.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS issue_wakeup_review_mirror_idx ON issue_wakeup (issue_id) WHERE review_watch='mirror';