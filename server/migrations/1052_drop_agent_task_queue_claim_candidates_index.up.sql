-- Claims no longer read queued runs in strict priority order; migration 1051
-- indexes the order they use. A server from before this change still finds its
-- order in idx_agent_task_queue_runtime_pending (004), which covers these rows.
DROP INDEX CONCURRENTLY IF EXISTS idx_agent_task_queue_claim_candidates;
