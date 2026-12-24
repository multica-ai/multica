-- MUL-11571: retire personal_access_token's legacy foreign key to "user"
-- (MUL-11569). Nothing deletes a user row, and the drop runs alone so it holds
-- "user" only for its own catalog update (see 936).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE personal_access_token DROP CONSTRAINT IF EXISTS personal_access_token_user_id_fkey;
