-- MUL-11570: retire the legacy foreign keys around autopilot triggers. None of
-- them had an index to look up its referencing rows, so every trigger delete
-- scanned autopilot_run and webhook_delivery, and every cascaded delivery
-- scanned webhook_delivery again for its replays. The application owns both
-- jobs from here (MUL-11569):
--
--   - on delete, DeleteAutopilotTrigger detaches runs and deletes deliveries
--     through the autopilot_id indexes;
--   - on write, CreateAutopilotRun and CreateWebhookDelivery take the
--     FOR KEY SHARE lock on the trigger row that the keys used to take.
--
-- Rows an older server leaves behind while this rolls out (a run still naming
-- a deleted trigger, a delivery of one) are history that every reader already
-- treats as "no trigger", and they still go with their workspace.
--
-- DROP CONSTRAINT is catalog-only, but it takes ACCESS EXCLUSIVE on both the
-- referencing and the referenced table. None of these tables is hot, so one
-- transaction drops all three. Fail fast and retry on the next run rather than
-- queueing traffic behind a pending lock, the same as 825.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE autopilot_run DROP CONSTRAINT IF EXISTS autopilot_run_trigger_id_fkey;
ALTER TABLE webhook_delivery DROP CONSTRAINT IF EXISTS webhook_delivery_trigger_id_fkey;
ALTER TABLE webhook_delivery DROP CONSTRAINT IF EXISTS webhook_delivery_replayed_from_delivery_id_fkey;
