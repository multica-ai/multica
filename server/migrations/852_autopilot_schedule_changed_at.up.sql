-- NULL preserves the existing catch-up history of untouched schedules.
ALTER TABLE autopilot_trigger ADD COLUMN IF NOT EXISTS schedule_changed_at timestamptz;
