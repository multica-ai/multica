-- MUL-11571: retire pinned_item's legacy foreign key to "user" (MUL-11569).
-- Nothing deletes a user row, and the drop runs alone so it holds "user" only
-- for its own catalog update (see 936).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE pinned_item DROP CONSTRAINT IF EXISTS pinned_item_user_id_fkey;
