-- MUL-11577: retire agent's legacy foreign key to agent_runtime (MUL-11569).
-- The drop runs alone, so it holds only agent and agent_runtime (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_runtime_id_fkey;
