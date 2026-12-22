CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS chat_session_squad_main_idx
ON chat_session(workspace_id, creator_id, squad_id) WHERE is_squad_main;
