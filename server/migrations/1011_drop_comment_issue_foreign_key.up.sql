-- MUL-11577: retire comment's legacy foreign key to issue (MUL-11569). The
-- drop runs alone, so it holds only comment and issue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE comment DROP CONSTRAINT IF EXISTS comment_issue_id_fkey;
