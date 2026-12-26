-- MUL-11577: retire autopilot_run's legacy foreign key to issue (MUL-11569).
-- The drop runs alone, so it holds only autopilot_run and issue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE autopilot_run DROP CONSTRAINT IF EXISTS autopilot_run_issue_id_fkey;
