-- MUL-11571: retire lark_installation's legacy foreign key to "user"
-- (MUL-11569). Nothing deletes a user row, and the drop runs alone so it holds
-- "user" only for its own catalog update (see 936).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE lark_installation DROP CONSTRAINT IF EXISTS lark_installation_installer_user_id_fkey;
