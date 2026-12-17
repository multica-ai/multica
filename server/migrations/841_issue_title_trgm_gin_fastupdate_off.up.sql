-- MUL-11408: turn off GIN fast update on the issue table's GIN indexes,
-- one index per migration (841-845).
--
-- With fastupdate on (the default), GIN insertions go to a pending list, and
-- the write that pushes the list past gin_pending_list_limit (4MB by default)
-- merges the whole list into the index before it commits. A non-HOT issue
-- update inserts every title trigram and bigram again even when the title is
-- unchanged, so that merge regularly lands on an ordinary issue write, which
-- keeps its row lock for the whole merge while other writes to the same issue
-- queue behind it. With fastupdate off each write inserts its own keys: a
-- small constant cost instead of an occasional long stall.
--
-- Changing a GIN storage parameter is catalog-only but takes ACCESS EXCLUSIVE
-- on the index (not the table). While that lock is queued, every statement
-- that plans against issue or writes it waits, so bound the wait and retry on
-- the next run, as in 536 and 825. One index per migration keeps each
-- transaction to a single such lock. Entries already in the pending list stay
-- there until autovacuum or gin_clean_pending_list() merges them; see
-- cmd/migrate/README.md.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER INDEX IF EXISTS idx_issue_title_trgm SET (fastupdate = off);
