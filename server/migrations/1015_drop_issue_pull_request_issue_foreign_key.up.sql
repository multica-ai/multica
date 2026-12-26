-- MUL-11577: retire issue_pull_request's legacy foreign key to issue
-- (MUL-11569). The drop runs alone, so it holds only issue_pull_request and
-- issue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue_pull_request DROP CONSTRAINT IF EXISTS issue_pull_request_issue_id_fkey;
