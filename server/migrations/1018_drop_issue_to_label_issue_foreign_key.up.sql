-- MUL-11577: retire issue_to_label's legacy foreign key on issue_id to issue
-- (MUL-11569). The drop runs alone, so it holds only issue_to_label and issue
-- (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE issue_to_label DROP CONSTRAINT IF EXISTS issue_to_label_issue_id_fkey;
