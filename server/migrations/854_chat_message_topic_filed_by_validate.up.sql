-- Validate the CHECK 853 added NOT VALID. SHARE UPDATE EXCLUSIVE lets normal
-- reads and writes continue during the scan.
ALTER TABLE chat_message VALIDATE CONSTRAINT chat_message_topic_filed_by_check;
