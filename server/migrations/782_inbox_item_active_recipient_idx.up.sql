CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_inbox_item_active_recipient
    ON inbox_item (recipient_type, recipient_id, workspace_id, created_at DESC)
    WHERE archived = false;
