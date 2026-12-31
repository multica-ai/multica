-- MUL-11185: retire 046's table-wide (workspace_id, name) constraint, which
-- kept an archived agent's name reserved. 824's partial index keeps active
-- agent names unique.
--
-- Dropping the constraint is catalog-only, but it needs ACCESS EXCLUSIVE on
-- agent, which task dispatch reads and writes continuously. Fail fast and
-- retry on the next run rather than queueing traffic behind a pending lock,
-- the same as 490 and 549.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_workspace_name_unique;
