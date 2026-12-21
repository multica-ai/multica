ALTER TABLE chat_message DROP CONSTRAINT IF EXISTS chat_message_topic_filed_by_check;
ALTER TABLE chat_message DROP COLUMN IF EXISTS topic_filed_by;
ALTER TABLE chat_message DROP COLUMN IF EXISTS topic_id;
