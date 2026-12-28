-- Comment lists and chat history mark a reply as a Telepathy reply.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_telepathy_message_reply
    ON telepathy_message ((COALESCE(reply_comment_id, reply_chat_message_id))) WHERE replied_at IS NOT NULL;
