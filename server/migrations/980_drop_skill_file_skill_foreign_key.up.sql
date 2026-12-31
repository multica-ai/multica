-- MUL-11576: retire skill_file's legacy foreign key to skill
-- (MUL-11569). The drop runs alone, so it holds only skill_file and
-- skill (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE skill_file DROP CONSTRAINT IF EXISTS skill_file_skill_id_fkey;
