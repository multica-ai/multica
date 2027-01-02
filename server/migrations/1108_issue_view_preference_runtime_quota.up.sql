-- Per-user hidden runtime IDs for the Runtime Quotas popover: one per-user
-- document per workspace, keyed by user id like the sidebar scopes.
SET LOCAL lock_timeout = '2s';
ALTER TABLE issue_view_preference DROP CONSTRAINT IF EXISTS issue_view_preference_scope_type_check;
ALTER TABLE issue_view_preference ADD CONSTRAINT issue_view_preference_scope_type_check
    CHECK (scope_type IN ('workspace', 'my', 'project', 'sidebar', 'sidebar_projects', 'projects_page', 'v1_sidebar', 'v1_projects', 'runtime_quota')) NOT VALID;
ALTER TABLE issue_view_preference VALIDATE CONSTRAINT issue_view_preference_scope_type_check;
