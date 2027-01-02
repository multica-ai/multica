ALTER TABLE autopilot_trigger
    DROP CONSTRAINT IF EXISTS ck_autopilot_trigger_calendar;

ALTER TABLE autopilot_trigger
    DROP COLUMN IF EXISTS calendar;
