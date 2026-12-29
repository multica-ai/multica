-- MUL-12548: storage cleanup reads one workspace's requests for file links
-- (ListReferencedAttachments). No index led with workspace_id, so that read
-- the requests of every workspace.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_app_action_request_workspace
    ON app_action_request (workspace_id);
