-- MUL-11403: TaskHasActiveDelegatedRecovery runs twice on every task:failed
-- and looks unsettled recovery comments up by source_task_id. The only index
-- with this predicate is keyed on (created_at, id) for the recovery sweeper's
-- ordered scan, so each lookup walked the whole unsettled set and filtered
-- source_task_id from the heap. Keyed on source_task_id with the same
-- predicate, the lookup reads one index entry. The (created_at, id) index
-- stays for ListPendingDelegatedFailureRecoveries.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_comment_delegated_failure_unsettled_task
ON comment (source_task_id)
WHERE author_type = 'system'
  AND type = 'progress_update'
  AND source_task_id IS NOT NULL
  AND recovery_settled_at IS NULL;
