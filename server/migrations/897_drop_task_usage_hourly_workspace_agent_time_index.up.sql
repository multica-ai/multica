-- MUL-11568: migration 101 built this for the dashboard "by agent" panel, but
-- ListDashboardUsageByAgent filters on (workspace_id, bucket_hour) and only
-- groups by agent_id, which idx_task_usage_hourly_workspace_time serves. No
-- query filters task_usage_hourly by agent_id; the rollup keys on the unique
-- index that leads with bucket_hour.
DROP INDEX CONCURRENTLY IF EXISTS idx_task_usage_hourly_workspace_agent_time;
