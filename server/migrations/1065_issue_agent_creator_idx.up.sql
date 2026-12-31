-- MUL-10903: ListMetAgentNames looks up the issues an agent created.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_workspace_agent_creator
    ON issue (workspace_id, creator_id)
    WHERE creator_type = 'agent';
