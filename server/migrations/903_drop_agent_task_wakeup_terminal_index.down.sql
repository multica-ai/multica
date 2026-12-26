CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_task_wakeup_terminal_idx
    ON agent_task_queue ((context->>'wakeup_id'), created_at DESC, id DESC)
    WHERE context->>'wakeup_id' IS NOT NULL
      AND status NOT IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory');
