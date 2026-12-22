SET LOCAL lock_timeout = '2s';
ALTER TABLE chat_session DROP COLUMN IF EXISTS is_squad_main, DROP COLUMN IF EXISTS squad_id;
