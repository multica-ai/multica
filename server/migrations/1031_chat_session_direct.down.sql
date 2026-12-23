SET LOCAL lock_timeout = '2s';
ALTER TABLE chat_session DROP COLUMN IF EXISTS is_agent_main, DROP COLUMN IF EXISTS squad_id;
