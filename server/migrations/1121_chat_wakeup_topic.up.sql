-- The topic a wakeup's turn belongs to; NULL fires into the general stream.
ALTER TABLE chat_wakeup ADD COLUMN IF NOT EXISTS topic_id UUID;
