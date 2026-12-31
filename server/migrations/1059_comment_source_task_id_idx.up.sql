-- MUL-12401: nothing could look a run's comments up by source_task_id, so
-- ListIssueUnread walked each unread issue's comments newest first until it met
-- one from the unread run, and read all of them when the run left none. A run
-- leaves few comments, so created_at is not part of the key.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_comment_source_task_id
    ON comment (source_task_id)
    WHERE source_task_id IS NOT NULL;
