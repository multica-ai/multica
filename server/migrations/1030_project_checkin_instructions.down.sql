ALTER TABLE project
  DROP COLUMN IF EXISTS checkin_daily_time,
  DROP COLUMN IF EXISTS checkin_instructions;
