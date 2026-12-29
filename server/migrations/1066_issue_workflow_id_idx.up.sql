CREATE INDEX CONCURRENTLY IF NOT EXISTS issue_workflow_id_idx
    ON issue (workspace_id, workflow_id) WHERE workflow_id IS NOT NULL;
