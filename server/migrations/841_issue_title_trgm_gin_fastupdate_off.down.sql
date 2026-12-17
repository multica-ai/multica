-- MUL-11408: restore the default (fastupdate on), with the same lock bound as
-- the up migration.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER INDEX IF EXISTS idx_issue_title_trgm RESET (fastupdate);
