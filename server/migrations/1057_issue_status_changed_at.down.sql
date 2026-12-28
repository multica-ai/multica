SET LOCAL lock_timeout = '2s';

DROP TRIGGER IF EXISTS issue_status_changed_at ON issue;
DROP FUNCTION IF EXISTS set_issue_status_changed_at();
ALTER TABLE issue DROP COLUMN IF EXISTS status_changed_at;
