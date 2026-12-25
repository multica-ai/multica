-- MUL-11577: retire agent_skill's legacy foreign key to agent (MUL-11569). The
-- drop runs alone, so it holds only agent_skill and agent (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent_skill DROP CONSTRAINT IF EXISTS agent_skill_agent_id_fkey;
