CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_chat_session_issue
    ON chat_session (issue_id) WHERE issue_id IS NOT NULL;
