CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_attachment_doc ON attachment (workspace_id, doc_id) WHERE doc_id IS NOT NULL;
