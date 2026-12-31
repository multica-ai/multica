-- MUL-11577: retire webhook_delivery's legacy foreign key to autopilot
-- (MUL-11569). The drop runs alone, so it holds only webhook_delivery and
-- autopilot (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE webhook_delivery DROP CONSTRAINT IF EXISTS webhook_delivery_autopilot_id_fkey;
