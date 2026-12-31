-- MUL-11577: retire lark_installation's legacy foreign key to agent
-- (MUL-11569). The drop runs alone, so it holds only lark_installation and
-- agent (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE lark_installation DROP CONSTRAINT IF EXISTS lark_installation_agent_id_fkey;
