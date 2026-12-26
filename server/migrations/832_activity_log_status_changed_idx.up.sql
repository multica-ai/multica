-- MUL-11271: project progress (ListIssueStatusChangesSince) reads the status
-- changes of every issue in a project since the history window start. The
-- keyset index has no action column, so each issue's whole activity in the
-- window had to be fetched and filtered, and for large projects the planner
-- fell back to a parallel scan of the full activity log. This partial index
-- holds only status changes, keyed the way the query looks them up.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_activity_log_status_changed
    ON activity_log (issue_id, created_at)
    WHERE action = 'status_changed';
