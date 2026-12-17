SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER INDEX IF EXISTS idx_issue_metadata_gin RESET (fastupdate);
