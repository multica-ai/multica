-- MUL-11577: retire activity_log's legacy foreign key to issue (MUL-11569).
-- The drop runs alone, so it holds only activity_log and issue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE activity_log DROP CONSTRAINT IF EXISTS activity_log_issue_id_fkey;
