-- MUL-11564: idx_agent_runtime_workspace is a leading prefix of both
-- idx_agent_runtime_status (workspace_id, status) and
-- idx_agent_runtime_workspace_id_keyset (workspace_id, id) from migration 283,
-- and either serves every lookup this index served.
DROP INDEX CONCURRENTLY IF EXISTS idx_agent_runtime_workspace;
