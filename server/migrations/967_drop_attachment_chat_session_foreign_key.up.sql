-- MUL-11576: retire attachment's legacy foreign key to chat_session
-- (MUL-11569). The drop runs alone, so it holds only attachment and
-- chat_session (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE attachment DROP CONSTRAINT IF EXISTS attachment_chat_session_id_fkey;
