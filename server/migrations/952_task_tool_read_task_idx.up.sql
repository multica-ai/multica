-- Token attribution reads a task's tool reads by task_id when displaying a
-- run, and the per-task repeat-read aggregate groups by it.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_tool_read_task
    ON task_tool_read (task_id, args_digest);
