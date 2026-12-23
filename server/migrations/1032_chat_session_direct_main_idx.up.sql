CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS chat_session_direct_main_idx
    ON chat_session (workspace_id, creator_id, (squad_id IS NULL), (COALESCE(squad_id, agent_id)))
    WHERE is_agent_main IS TRUE;
