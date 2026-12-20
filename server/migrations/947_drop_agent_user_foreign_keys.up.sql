-- MUL-11571: retire agent's two legacy foreign keys to "user" (MUL-11569).
-- Neither had a delete action, and nothing deletes a user row (see 936).
--
-- Each drop locks both agent and "user", the two hottest tables a key can
-- join, so this transaction drops nothing else (see 936 for why each table
-- gets its own). Same fail-fast settings as 936; server/cmd/migrate/README.md
-- describes running it by hand at a quiet time.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_archived_by_fkey;
ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_owner_id_fkey;
