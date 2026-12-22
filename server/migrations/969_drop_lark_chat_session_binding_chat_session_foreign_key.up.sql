-- MUL-11576: retire lark_chat_session_binding's legacy foreign key to chat_session
-- (MUL-11569). The drop runs alone, so it holds only lark_chat_session_binding and
-- chat_session (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE lark_chat_session_binding DROP CONSTRAINT IF EXISTS lark_chat_session_binding_chat_session_id_fkey;
