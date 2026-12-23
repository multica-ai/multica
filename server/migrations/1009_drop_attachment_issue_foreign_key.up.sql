-- MUL-11577: retire attachment's legacy foreign key to issue (MUL-11569). The
-- drop runs alone, so it holds only attachment and issue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE attachment DROP CONSTRAINT IF EXISTS attachment_issue_id_fkey;
