-- MUL-11185: retire 046's table-wide (workspace_id, name) constraint, which
-- kept an archived agent's name reserved. 819's partial index keeps active
-- agent names unique.
ALTER TABLE agent DROP CONSTRAINT IF EXISTS agent_workspace_name_unique;
