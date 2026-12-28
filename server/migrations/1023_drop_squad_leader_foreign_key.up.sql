-- MUL-11577: retire squad's legacy foreign key on leader_id to agent
-- (MUL-11569). The drop runs alone, so it holds only squad and agent (see
-- 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE squad DROP CONSTRAINT IF EXISTS squad_leader_id_fkey;
