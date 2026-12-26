-- Statutory-holiday calendar day filter for issue wakeup cron rules.
--
-- `calendar` selects the post-cron day filter the dispatcher applies to each
-- cron occurrence, mirroring autopilot_trigger.calendar (987):
--
--   none    (default) no filtering; the cron expression alone decides the day.
--   workday          fire only on statutory working days (Mon-Fri minus
--                    designated rest days, plus weekends swapped into working
--                    days by official adjusted-workday schedules).
--   holiday          fire only on designated rest days (statutory holidays and
--                    adjusted consecutive days off); swapped working weekends
--                    do NOT fire.
--
-- Only valid on kind='cron' rows; the service enforces that on write. With a
-- non-none calendar the cron's day-of-week field is a documentation value
-- ('1-5' for workday, '*' for holiday): day selection belongs to this column
-- plus the embedded holiday arrangement, not to the dow text.
ALTER TABLE issue_wakeup
    ADD COLUMN IF NOT EXISTS calendar TEXT NOT NULL DEFAULT 'none';

ALTER TABLE issue_wakeup
    ADD CONSTRAINT ck_issue_wakeup_calendar
    CHECK (calendar IN ('none', 'workday', 'holiday'));
