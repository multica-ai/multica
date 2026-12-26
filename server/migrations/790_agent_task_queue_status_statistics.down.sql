-- Restore the column to default_statistics_target. The next ANALYZE uses the
-- default sample size; existing statistics are left as they are.
ALTER TABLE agent_task_queue ALTER COLUMN status SET STATISTICS -1;
