CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_jira_issue_link_workspace
    ON jira_issue_link (workspace_id);
