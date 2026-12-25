CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_security_audit_event_actor
    ON security_audit_event (actor_id, occurred_at DESC);
