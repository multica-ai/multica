-- MUL-11408: see 841.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER INDEX IF EXISTS idx_issue_properties_gin SET (fastupdate = off);
