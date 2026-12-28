-- MUL-11566: this index (migration 526) served only the latest finished run
-- of each rule in ListWorkspaceWakeups. agent_task_wakeup_lookup_idx (522)
-- leads with the same wakeup_id key in created_at DESC order, so that lookup
-- reads it newest first and skips the rule's few active runs.
DROP INDEX CONCURRENTLY IF EXISTS agent_task_wakeup_terminal_idx;
