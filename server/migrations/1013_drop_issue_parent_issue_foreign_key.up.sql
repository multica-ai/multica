-- MUL-11577: retire issue's legacy self-referencing foreign key on
-- parent_issue_id (MUL-11569). The drop runs alone, so it holds only issue
-- (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue DROP CONSTRAINT IF EXISTS issue_parent_issue_id_fkey;
