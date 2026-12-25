-- MUL-11577: retire inbox_item's legacy foreign key to issue (MUL-11569). The
-- drop runs alone, so it holds only inbox_item and issue (see 993).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE inbox_item DROP CONSTRAINT IF EXISTS inbox_item_issue_id_fkey;
