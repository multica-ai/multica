ALTER TABLE issue_wakeup ADD COLUMN IF NOT EXISTS allow_checkin boolean NOT NULL DEFAULT false;
