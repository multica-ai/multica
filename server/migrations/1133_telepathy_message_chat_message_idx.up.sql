-- Chat history hydrates the Telepathy card on its carrier chat message.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_telepathy_message_chat_message
    ON telepathy_message (chat_message_id) WHERE chat_message_id IS NOT NULL;
