-- MUL-11444: the project activity feed (ListProjectActivity) shows eight
-- actions out of an issue's activity. The keyset index has no action column,
-- so every activity row of every issue in the project was read from the heap,
-- filtered by action, and sorted before the page limit. This partial index
-- holds only those actions, keyed so each issue's newest feed rows are read
-- from the index alone. The query lists the same actions as literals so the
-- generic plan can prove the predicate.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_activity_log_project_feed
    ON activity_log (issue_id, created_at DESC, id DESC)
    WHERE action IN ('created', 'status_changed', 'assignee_changed', 'priority_changed',
                     'start_date_changed', 'due_date_changed', 'title_changed', 'duplicate_marked');
