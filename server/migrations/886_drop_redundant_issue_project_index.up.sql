-- MUL-11564: idx_issue_project is a leading prefix of idx_issue_project_status
-- (project_id, workspace_id, status) from migration 443, which serves every
-- lookup this index served.
DROP INDEX CONCURRENTLY IF EXISTS idx_issue_project;
