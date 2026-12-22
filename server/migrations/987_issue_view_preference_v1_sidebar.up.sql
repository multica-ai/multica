-- Multica 1.0 single-sidebar preferences (pinned agents, dismissed recent
-- agents, curated static projects & order, section collapse states) follow
-- the user across Web and Desktop: one per-user document, keyed by user id.
ALTER TABLE issue_view_preference DROP CONSTRAINT issue_view_preference_scope_type_check;
ALTER TABLE issue_view_preference ADD CONSTRAINT issue_view_preference_scope_type_check
    CHECK (scope_type IN ('workspace', 'my', 'project', 'sidebar', 'sidebar_projects', 'projects_page', 'v1_sidebar'));
