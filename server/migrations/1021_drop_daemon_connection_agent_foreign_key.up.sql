-- MUL-11577: retire daemon_connection's legacy foreign key to agent
-- (MUL-11569). The drop runs alone, so it holds only daemon_connection and
-- agent (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE daemon_connection DROP CONSTRAINT IF EXISTS daemon_connection_agent_id_fkey;
