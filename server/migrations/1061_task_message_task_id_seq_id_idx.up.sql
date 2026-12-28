-- Cursor pages order by (seq, id) because seq is not unique. The existing
-- (task_id, seq) index cannot produce that order, so PostgreSQL would sort the
-- whole transcript before LIMIT; this covering key lets the page scan stop
-- after page_limit rows. The older index is left in place deliberately, same
-- as migration 279: dropping it needs its own direction-aware migration with
-- invalid-index cleanup for rollback.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_message_task_id_seq_id
    ON task_message (task_id, seq, id);
