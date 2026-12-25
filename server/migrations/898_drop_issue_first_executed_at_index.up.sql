-- MUL-11568: migration 050 built this for an nth_issue_for_workspace count
-- that was never implemented (analytics leaves that ordinal to PostHog). The
-- only query touching first_executed_at is MarkIssueFirstExecuted, which
-- updates by primary key.
DROP INDEX CONCURRENTLY IF EXISTS idx_issue_first_executed_at;
