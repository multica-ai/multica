-- MUL-11564: idx_skill_workspace is a leading prefix of the unique key
-- (workspace_id, name), which serves every lookup this index served.
DROP INDEX CONCURRENTLY IF EXISTS idx_skill_workspace;
