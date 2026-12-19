-- idx_attachment_issue_workspace (868) leads with issue_id under the same
-- predicate and serves every lookup this index served.
DROP INDEX CONCURRENTLY IF EXISTS idx_attachment_issue;
