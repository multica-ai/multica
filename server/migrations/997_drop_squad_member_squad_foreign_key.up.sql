-- MUL-11577: retire squad_member's legacy foreign key to squad (MUL-11569).
-- The drop runs alone, so it holds only squad_member and squad (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE squad_member DROP CONSTRAINT IF EXISTS squad_member_squad_id_fkey;
