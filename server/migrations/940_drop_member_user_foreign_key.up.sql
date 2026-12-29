-- MUL-11571: retire member's legacy foreign key to "user" (MUL-11569). Nothing
-- deletes a user row, and the drop runs alone so it holds "user" only for its
-- own catalog update (see 936).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE member DROP CONSTRAINT IF EXISTS member_user_id_fkey;
