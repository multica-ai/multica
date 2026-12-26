CREATE INDEX CONCURRENTLY IF NOT EXISTS project_channel_session_idx ON project_channel_post (session_id) WHERE session_id IS NOT NULL;
