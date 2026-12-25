-- MUL-11571: retire agent_runtime's legacy foreign key to "user" (MUL-11569).
-- It had no delete action, and nothing deletes a user row (see 936).
--
-- The drop locks both agent_runtime and "user", both hot, so it runs alone.
-- Same fail-fast settings as 936; server/cmd/migrate/README.md describes
-- running it by hand at a quiet time.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent_runtime DROP CONSTRAINT IF EXISTS agent_runtime_owner_id_fkey;
