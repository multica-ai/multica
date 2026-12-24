-- MUL-11577: retire issue_dependency's legacy foreign keys on issue_id and
-- depends_on_issue_id to issue (MUL-11569). The drop runs alone, so it holds
-- only issue_dependency and issue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue_dependency DROP CONSTRAINT IF EXISTS issue_dependency_issue_id_fkey;
ALTER TABLE issue_dependency DROP CONSTRAINT IF EXISTS issue_dependency_depends_on_issue_id_fkey;
