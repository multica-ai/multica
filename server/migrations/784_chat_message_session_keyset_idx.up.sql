CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chat_message_session_keyset
    ON chat_message (chat_session_id, created_at DESC, id DESC);
