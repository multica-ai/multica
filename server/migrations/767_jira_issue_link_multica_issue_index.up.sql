CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_jira_issue_link_multica_issue
    ON jira_issue_link (multica_issue_id);
