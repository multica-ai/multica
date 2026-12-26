-- Quote reply in chat (MUL-12061): the earlier message a user message replies
-- to. Nullable with no default, so this only updates the catalog. No foreign
-- key: a quote whose original was deleted keeps its id and reads as
-- unavailable. Fail fast on a busy table instead of queueing ACCESS EXCLUSIVE
-- in front of every chat query.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_message
    ADD COLUMN IF NOT EXISTS quoted_message_id UUID;
