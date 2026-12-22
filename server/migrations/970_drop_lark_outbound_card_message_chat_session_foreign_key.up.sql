-- MUL-11576: retire lark_outbound_card_message's legacy foreign key to chat_session
-- (MUL-11569). The drop runs alone, so it holds only lark_outbound_card_message and
-- chat_session (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE lark_outbound_card_message DROP CONSTRAINT IF EXISTS lark_outbound_card_message_chat_session_id_fkey;
