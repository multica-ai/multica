-- MUL-12029: ListStaleOfflineRuntimeGCCandidates skips every runtime that still
-- owns a task with completed_at IS NULL. The other runtime_id indexes either
-- hold every finished task too or filter on status, which does not imply that
-- predicate, so the check could read all of agent_task_queue and exceed the
-- time runtime GC allows it. A task leaves this index when it finishes, so the
-- index stays as small as the number of unfinished tasks.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_runtime_unfinished
    ON agent_task_queue (runtime_id)
    WHERE completed_at IS NULL;
