-- NULL marks unclassified history. Explicit side conversations are never
-- adopted, even after their previous main was archived.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';
ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS is_agent_main boolean,
    ADD COLUMN IF NOT EXISTS squad_id uuid;
