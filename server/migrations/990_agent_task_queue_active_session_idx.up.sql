-- MUL-11992: QoderSessionHasActiveTask asks whether any live task still uses a
-- session, up to 40 times per supervisor tick. No index leads with session_id,
-- so each check read every live task on the platform and filtered by session.
--
-- The partial predicate repeats the query's status list verbatim, so the
-- generic plan can prove it. A finished task leaves the index, and a task that
-- has no session yet never enters it.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_active_session
    ON agent_task_queue (session_id)
    WHERE session_id IS NOT NULL
      AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred');
