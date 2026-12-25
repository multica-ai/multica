-- The scheduler reads the due personal check-ins every tick (MUL-12129), as
-- idx_project_checkin_due serves the ones on project.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_project_member_chat_checkin_due
    ON project_member_chat (checkin_next_at)
    WHERE checkin_enabled = TRUE AND checkin_next_at IS NOT NULL;
