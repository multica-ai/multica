CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_comment_delivery_task
    ON task_comment_delivery (task_id);
