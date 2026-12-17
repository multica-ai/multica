CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_notify_cursor_pending_since
    ON issue_notify_cursor (pending_since)
    WHERE pending_since IS NOT NULL;
