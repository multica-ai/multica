CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_attachment_issue ON attachment (issue_id) WHERE issue_id IS NOT NULL;
