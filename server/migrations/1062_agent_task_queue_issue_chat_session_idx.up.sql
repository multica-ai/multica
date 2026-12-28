CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_issue_chat_session
    ON agent_task_queue (issue_chat_session_id) WHERE issue_chat_session_id IS NOT NULL;
