-- Keep the original leader on the session. A change of leader must not
-- transfer an existing private conversation to a different agent.
ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS squad_id uuid;
