-- PostgreSQL cannot mark a validated constraint NOT VALID again; recreate it
-- to restore the state right after 964.
ALTER TABLE chat_message DROP CONSTRAINT IF EXISTS chat_message_topic_filed_by_check;
ALTER TABLE chat_message ADD CONSTRAINT chat_message_topic_filed_by_check
    CHECK (topic_filed_by IN ('person', 'prefix', 'reply', 'router', 'fallback', 'agent', 'move', 'wakeup'))
    NOT VALID;
