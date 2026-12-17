-- A topic's number is unique within its chat; it is what T7 resolves through.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_chat_topic_session_number
    ON chat_topic (chat_session_id, number);
