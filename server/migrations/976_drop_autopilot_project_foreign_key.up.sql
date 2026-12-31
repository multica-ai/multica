-- MUL-11576: retire autopilot's legacy foreign key to project
-- (MUL-11569). The drop runs alone, so it holds only autopilot and
-- project (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE autopilot DROP CONSTRAINT IF EXISTS autopilot_project_id_fkey;
