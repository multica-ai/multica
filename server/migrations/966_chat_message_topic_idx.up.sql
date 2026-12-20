-- Serves the topic-filtered message page and a topic's recent messages. Only
-- messages filed into a topic are indexed.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chat_message_session_topic
    ON chat_message (chat_session_id, topic_id, created_at)
    WHERE topic_id IS NOT NULL;
