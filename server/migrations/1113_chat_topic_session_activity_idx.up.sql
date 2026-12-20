-- Serves a chat's topic list (open first, most recently active first) and the
-- active-topic index rendered into every topic turn.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chat_topic_session_activity
    ON chat_topic (chat_session_id, status, last_activity_at DESC);
