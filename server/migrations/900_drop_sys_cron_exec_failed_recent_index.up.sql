-- MUL-11568: migration 113 built this for a "most recent FAILED per job" read
-- that the scheduler never issues. tryClaim, latestPlan and latestPlans all
-- look rows up by (job_name, scope_kind, scope_id[, plan_time]) on
-- uq_sys_cron_execution.
DROP INDEX CONCURRENTLY IF EXISTS idx_sys_cron_exec_failed_recent;
