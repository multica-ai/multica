CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chat_message_assistant_unread
    ON chat_message (chat_session_id, created_at DESC)
    WHERE role = 'assistant';
