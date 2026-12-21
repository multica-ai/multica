-- MUL-11577: retire autopilot_trigger's legacy foreign key to autopilot
-- (MUL-11569). The drop runs alone, so it holds only autopilot_trigger and
-- autopilot (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE autopilot_trigger DROP CONSTRAINT IF EXISTS autopilot_trigger_autopilot_id_fkey;
