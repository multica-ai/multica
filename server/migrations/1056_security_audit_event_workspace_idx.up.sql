CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_security_audit_event_workspace
    ON security_audit_event (workspace_id, occurred_at DESC, id DESC);
