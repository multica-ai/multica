-- MUL-11577: retire chat_session's legacy foreign key to agent_runtime
-- (MUL-11569). The drop runs alone, so it holds only chat_session and
-- agent_runtime (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_session DROP CONSTRAINT IF EXISTS chat_session_runtime_id_fkey;
