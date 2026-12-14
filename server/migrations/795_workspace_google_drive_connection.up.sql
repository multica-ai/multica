CREATE TABLE workspace_google_drive_connection (
    workspace_id UUID PRIMARY KEY,
    root_folder_id TEXT,
    root_folder_name TEXT,
    shared_drive_id TEXT,
    refresh_token BYTEA,
    pending_state BYTEA,
    pending_actor_id UUID,
    pending_verifier BYTEA,
    pending_folder_id TEXT,
    pending_expires_at TIMESTAMPTZ,
    pending_claimed BOOLEAN NOT NULL DEFAULT false
);
