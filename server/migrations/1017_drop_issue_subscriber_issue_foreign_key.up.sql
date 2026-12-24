-- MUL-11577: retire issue_subscriber's legacy foreign key to issue
-- (MUL-11569). The drop runs alone, so it holds only issue_subscriber and
-- issue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue_subscriber DROP CONSTRAINT IF EXISTS issue_subscriber_issue_id_fkey;
