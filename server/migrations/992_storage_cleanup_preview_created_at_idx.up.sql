-- Every storage cleanup preview first deletes the previews that expired
-- (DeleteExpiredStorageCleanupPreviews). The primary key leads with
-- workspace_id, so finding them by age read the previews of every workspace.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_storage_cleanup_preview_created_at
    ON storage_cleanup_preview (created_at);
