-- NULL is unclassified history. A deliberate side chat must never become
-- the main thread just because it received a newer message.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';
ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS is_agent_main boolean;
