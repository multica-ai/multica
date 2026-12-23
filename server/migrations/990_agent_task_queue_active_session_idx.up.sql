-- MUL-11992: QoderSessionHasActiveTask asks whether any live task still uses a
-- session, up to 40 times per supervisor tick. No index leads with session_id,
-- so each check read every live task on the platform and filtered by session.
--
-- session_id is text of any length, set by every provider, and a btree entry is
-- limited to about 2,700 bytes. Indexing the whole value would let one long id
-- fail this build or, later, the write that records a task's session, so the
-- index holds the first 256 characters and the query compares the full value.
-- A hash index has no such limit, but Postgres sizes it for every row of the
-- table rather than the few live ones, and each vacuum reads all of it.
--
-- The expression and the partial predicate repeat the query's verbatim, so the
-- generic plan can use them. A finished task leaves the index, and a task that
-- has no session yet never enters it.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_active_session
    ON agent_task_queue (left(session_id, 256))
    WHERE session_id IS NOT NULL
      AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred');
