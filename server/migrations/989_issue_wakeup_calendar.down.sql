ALTER TABLE issue_wakeup DROP CONSTRAINT IF EXISTS ck_issue_wakeup_calendar;
ALTER TABLE issue_wakeup DROP COLUMN IF EXISTS calendar;
