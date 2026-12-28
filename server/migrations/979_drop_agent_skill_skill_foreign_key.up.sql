-- MUL-11576: retire agent_skill's legacy foreign key to skill
-- (MUL-11569). The drop runs alone, so it holds only agent_skill and
-- skill (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent_skill DROP CONSTRAINT IF EXISTS agent_skill_skill_id_fkey;
