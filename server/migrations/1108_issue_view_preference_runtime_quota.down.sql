SET LOCAL lock_timeout = '2s';
DELETE FROM issue_view_preference WHERE scope_type = 'runtime_quota';
ALTER TABLE issue_view_preference DROP CONSTRAINT IF EXISTS issue_view_preference_scope_type_check;
ALTER TABLE issue_view_preference ADD CONSTRAINT issue_view_preference_scope_type_check
    CHECK (scope_type IN ('workspace', 'my', 'project', 'sidebar', 'sidebar_projects', 'projects_page', 'v1_sidebar', 'v1_projects')) NOT VALID;
ALTER TABLE issue_view_preference VALIDATE CONSTRAINT issue_view_preference_scope_type_check;
