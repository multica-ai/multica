-- MUL-11564: idx_agent_workspace is a leading prefix of
-- idx_agent_workspace_id_keyset (workspace_id, id) from migration 281, which
-- serves every lookup this index served.
DROP INDEX CONCURRENTLY IF EXISTS idx_agent_workspace;
