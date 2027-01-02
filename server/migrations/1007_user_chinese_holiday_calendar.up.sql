-- Per-user opt-in preference for Chinese statutory holiday calendar options
-- in Autopilot schedules and issue wakeups.
-- NULL means follow the default (disabled).
ALTER TABLE "user"
    ADD COLUMN IF NOT EXISTS chinese_holiday_calendar BOOLEAN DEFAULT NULL;
