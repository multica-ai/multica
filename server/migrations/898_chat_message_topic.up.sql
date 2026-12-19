-- The topic a message belongs to (NULL: the chat's general stream) and how a
-- person's message was filed there. Assistant replies take their turn's topic.
--
-- The CHECK is added NOT VALID so this file holds ACCESS EXCLUSIVE on
-- chat_message only briefly; 899 validates it under SHARE UPDATE EXCLUSIVE.
-- Every existing row has a NULL topic_filed_by, so the validation cannot fail.
ALTER TABLE chat_message ADD COLUMN IF NOT EXISTS topic_id UUID;
ALTER TABLE chat_message ADD COLUMN IF NOT EXISTS topic_filed_by TEXT;
ALTER TABLE chat_message DROP CONSTRAINT IF EXISTS chat_message_topic_filed_by_check;
ALTER TABLE chat_message ADD CONSTRAINT chat_message_topic_filed_by_check
    CHECK (topic_filed_by IN ('person', 'prefix', 'reply', 'router', 'fallback', 'agent', 'move', 'wakeup'))
    NOT VALID;
