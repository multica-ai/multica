-- MUL-11576: retire chat_message's legacy foreign key to chat_session
-- (MUL-11569). The drop runs alone, so it holds only chat_message and
-- chat_session (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_message DROP CONSTRAINT IF EXISTS chat_message_chat_session_id_fkey;
