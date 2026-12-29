-- MUL-10903: ListMetAgentNames looks up the comments an agent wrote.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_comment_workspace_agent_author
    ON comment (workspace_id, author_id)
    WHERE author_type = 'agent' AND deleted_at IS NULL;
