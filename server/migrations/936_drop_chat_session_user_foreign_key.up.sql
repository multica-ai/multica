-- MUL-11571: retire the legacy foreign keys to "user" (MUL-11569), one
-- referencing table per migration, 936-948. Nothing deletes a user row:
-- account deletion anonymizes the user and removes the account's own rows
-- explicitly (account_deletion.sql), so none of these delete actions fires,
-- and with no delete there is no race for the keys' row locks to close. The
-- application already owns both jobs.
--
-- DROP CONSTRAINT is catalog-only, but it takes ACCESS EXCLUSIVE on the
-- referencing table and then on "user", which nearly every request reads. A
-- transaction that dropped several of these keys would hold "user" while it
-- waited for the next table's lock, stalling every query on "user" for that
-- wait, and could deadlock with a query that reads that table and then
-- "user". One table per transaction holds "user" only for its own catalog
-- update. Fail fast and retry on the next run rather than queueing traffic
-- behind a pending lock, the same as 825 and 906.
-- server/cmd/migrate/README.md describes running these by hand at a quiet time.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE chat_session DROP CONSTRAINT IF EXISTS chat_session_creator_id_fkey;
