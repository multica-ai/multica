CREATE INDEX CONCURRENTLY IF NOT EXISTS chat_folder_owner_idx ON chat_folder (workspace_id, creator_id, created_at, id);
