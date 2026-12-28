-- MUL-11577: retire lark_outbound_card_message's legacy foreign key to
-- agent_task_queue (MUL-11569). The drop runs alone, so it holds only
-- lark_outbound_card_message and agent_task_queue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE lark_outbound_card_message DROP CONSTRAINT IF EXISTS lark_outbound_card_message_task_id_fkey;
