-- Forward no-op: 825 drops agent_workspace_name_unique. This migration exists
-- so the down direction can rebuild the table-wide unique index CONCURRENTLY
-- (registered in concurrentDownIndexCleanups) before 825 down attaches it as
-- a constraint.
SELECT 1;
