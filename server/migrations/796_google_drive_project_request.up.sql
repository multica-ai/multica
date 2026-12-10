CREATE TABLE google_drive_project_request (
    workspace_id UUID NOT NULL,
    request_id UUID NOT NULL,
    actor_id UUID NOT NULL,
    root_folder_id TEXT NOT NULL,
    folder_id TEXT NOT NULL,
    folder_name TEXT NOT NULL,
    project_id UUID,
    PRIMARY KEY (workspace_id, request_id)
);
