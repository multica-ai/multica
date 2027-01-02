-- Workday/holiday schedule support for autopilot schedule triggers.
--
-- `calendar` selects the post-cron day filter the dispatcher applies to each
-- cron occurrence:
--
--   none    (default) no filtering; the cron expression alone decides the day.
--   workday          fire only on statutory working days (Mon-Fri minus
--                    designated rest days, plus weekends swapped into working
--                    days by official adjusted-workday schedules).
--   holiday          fire only on designated rest days (statutory holidays and
--                    adjusted consecutive days off); swapped working weekends
--                    do NOT fire.
--
-- With a non-none calendar the editor pins the cron's day-of-week field to a
-- documentation value (`1-5` for workday, `*` for holiday) and day selection
-- is decided by this column plus the holiday calendar data, not the dow text.
ALTER TABLE autopilot_trigger
    ADD COLUMN IF NOT EXISTS calendar TEXT NOT NULL DEFAULT 'none';

ALTER TABLE autopilot_trigger
    ADD CONSTRAINT ck_autopilot_trigger_calendar
    CHECK (calendar IN ('none', 'workday', 'holiday'));
