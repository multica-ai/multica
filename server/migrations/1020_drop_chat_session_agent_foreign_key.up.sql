-- MUL-11577: retire chat_session's legacy foreign key to agent (MUL-11569).
-- The drop runs alone, so it holds only chat_session and agent (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_session DROP CONSTRAINT IF EXISTS chat_session_agent_id_fkey;
