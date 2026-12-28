-- Deleting a workspace removes its rows from project_member_chat by
-- workspace_id. The table's other indexes start with project_id,
-- chat_session_id and checkin_next_at, so that delete read every member's chat
-- on the server.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_project_member_chat_workspace
    ON project_member_chat (workspace_id);
