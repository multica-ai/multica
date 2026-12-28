-- MUL-11576: retire issue's legacy foreign key to project
-- (MUL-11569). The drop runs alone, so it holds only issue and
-- project (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_project_id_fkey;
