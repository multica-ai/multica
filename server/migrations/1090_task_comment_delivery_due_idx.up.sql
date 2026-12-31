-- Drafts and posted handoffs are drained independently. An older
-- backlog of either kind should not be scanned to claim the other.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_comment_delivery_due
    ON task_comment_delivery ((comment_revision IS NULL), next_attempt_at, comment_id);
