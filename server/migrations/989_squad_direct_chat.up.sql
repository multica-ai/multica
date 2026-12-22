SET LOCAL lock_timeout = '2s';
ALTER TABLE chat_session ADD COLUMN squad_id uuid, ADD COLUMN is_squad_main boolean NOT NULL DEFAULT false;
