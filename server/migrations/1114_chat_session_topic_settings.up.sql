-- topic_seq allocates per-chat topic numbers (UPDATE ... SET topic_seq =
-- topic_seq + 1 RETURNING topic_seq), so numbers are never reused, even after
-- a merge. topic_context_budget is the context size, in tokens, past which a
-- topic turn starts a fresh session seeded with the topic note: NULL means the
-- default, 0 means never restart.
ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS topic_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS topic_context_budget INTEGER;
