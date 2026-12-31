CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_comment_delivery_due
    ON task_comment_delivery (next_attempt_at, comment_id);
