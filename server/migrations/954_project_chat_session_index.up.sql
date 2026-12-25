CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_project_chat_session
    ON project (workspace_id, chat_session_id)
    WHERE chat_session_id IS NOT NULL;
