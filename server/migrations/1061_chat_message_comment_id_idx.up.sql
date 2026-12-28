CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_chat_message_comment
    ON chat_message (comment_id) WHERE comment_id IS NOT NULL;
