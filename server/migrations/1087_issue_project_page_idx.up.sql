-- MUL-12786: a project's issue list in manual order read every issue of the
-- project and sorted them to return one page. Workspace and project are one key
-- because the planner multiplies the selectivities of separate conditions, and
-- then expects a single row and keeps the sort. ListIssues spells the same
-- expression; no other query matches it, so no other plan changes. That page
-- has no other index to use: do not drop this one while ListIssues needs it.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_project_page
    ON issue ((uuid_send(workspace_id) || uuid_send(project_id)), position, created_at DESC, id DESC)
    WHERE project_id IS NOT NULL;
