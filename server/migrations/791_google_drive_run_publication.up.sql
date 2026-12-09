CREATE TABLE google_drive_object (
    workspace_id UUID NOT NULL,
    scope TEXT NOT NULL,
    owner_id UUID NOT NULL,
    relative_path TEXT NOT NULL,
    parent_id TEXT NOT NULL,
    drive_id TEXT NOT NULL,
    PRIMARY KEY (workspace_id, scope, owner_id, relative_path)
);

CREATE TABLE google_drive_run_publication (
    run_id UUID PRIMARY KEY,
    workspace_id UUID NOT NULL,
    project_id UUID NOT NULL,
    issue_id UUID NOT NULL,
    issue_folder_id TEXT NOT NULL,
    run_folder_id TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('publishing', 'published', 'failed')),
    attempt_id UUID NOT NULL,
    manifest JSONB NOT NULL DEFAULT '[]'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
