-- MUL-11568: migration 042 built this for concurrency_policy, which 043
-- removed. Active-run lookups now key on issue_id (idx_autopilot_run_issue),
-- and the remaining issue_created checks sit behind id = $1 or inside an OR
-- this partial index cannot serve.
DROP INDEX CONCURRENTLY IF EXISTS idx_autopilot_run_status;
