-- MUL-11576: retire project_resource's legacy foreign key to project
-- (MUL-11569). The drop runs alone, so it holds only project_resource and
-- project (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE project_resource DROP CONSTRAINT IF EXISTS project_resource_project_id_fkey;
