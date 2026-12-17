-- MUL-11408: see 841. The index exists only where pg_bigm
-- is installed (446).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER INDEX IF EXISTS idx_issue_properties_bigm SET (fastupdate = off);
