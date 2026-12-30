-- MUL-11564: idx_member_workspace is a leading prefix of the unique key
-- (workspace_id, user_id), which serves every lookup this index served.
DROP INDEX CONCURRENTLY IF EXISTS idx_member_workspace;
