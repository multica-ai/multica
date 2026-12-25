-- The backfilled rows are part of the append-only trail, whose trigger only
-- lets maintenance delete rows older than the retention policy. Rolling back the copy
-- removes exactly the rows that came from activity_log, so the guard is
-- lifted for this statement only (the migration runs as the table owner).
ALTER TABLE security_audit_event DISABLE TRIGGER security_audit_event_no_update_delete;
DELETE FROM security_audit_event WHERE details->>'backfilled_from' = 'activity_log';
ALTER TABLE security_audit_event ENABLE TRIGGER security_audit_event_no_update_delete;
