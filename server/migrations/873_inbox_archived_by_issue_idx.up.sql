-- Archived counterpart of idx_inbox_active_by_issue (migration 201). Deleting
-- an archived inbox row removes the recipient's other archived rows on its
-- issue (DeleteInboxGroup), and restoring one brings them back
-- (UnarchiveInboxByIssue). Without this index those lookups can only read the
-- recipient's whole archive through idx_inbox_recipient_archived_created,
-- which grows without bound, or every recipient's rows on the issue through
-- idx_inbox_item_issue_id (MUL-11578). Rows without an issue are never looked
-- up this way. Keep this as the migration's only statement: PostgreSQL rejects
-- CREATE INDEX CONCURRENTLY inside a transaction.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_inbox_archived_by_issue
    ON inbox_item (workspace_id, recipient_type, recipient_id, issue_id)
    WHERE archived = true AND issue_id IS NOT NULL;
