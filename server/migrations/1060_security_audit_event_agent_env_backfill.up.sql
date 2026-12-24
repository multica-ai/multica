-- Copy the agent env reveal/update history from activity_log into the
-- security audit trail; the source rows are left in place. Each copy gets a
-- UUIDv7 derived from the original time (retention walks ids in time order)
-- and remembers its source row, which keeps the copy idempotent. These rows
-- predate request metadata, so client_ip, user_agent and credential columns
-- stay NULL.
INSERT INTO security_audit_event (
    id, occurred_at, workspace_id, actor_type, actor_id, actor_email,
    action, target_type, target_id, target_label, outcome, severity, details
)
SELECT
    encode(
        set_bit(set_bit(
            overlay(uuid_send(gen_random_uuid())
                    PLACING substring(int8send(floor(extract(epoch FROM a.created_at) * 1000)::bigint) FROM 3)
                    FROM 1 FOR 6),
            52, 1), 53, 1),
        'hex')::uuid,
    a.created_at,
    a.workspace_id,
    CASE WHEN a.actor_type IN ('member', 'agent', 'system') THEN a.actor_type ELSE 'member' END,
    a.actor_id,
    u.email,
    CASE a.action WHEN 'agent_env_revealed' THEN 'agent.env.revealed' ELSE 'agent.env.updated' END,
    'agent',
    a.details->>'agent_id',
    a.details->>'agent_name',
    'success',
    CASE a.action WHEN 'agent_env_revealed' THEN 'medium' ELSE 'info' END,
    (a.details - 'agent_id' - 'agent_name')
        || jsonb_build_object('backfilled_from', 'activity_log', 'source_activity_id', a.id)
FROM activity_log a
LEFT JOIN "user" u ON u.id = a.actor_id
WHERE a.action IN ('agent_env_revealed', 'agent_env_updated')
  AND NOT EXISTS (
      SELECT 1 FROM security_audit_event e
      WHERE e.workspace_id = a.workspace_id
        AND e.details->>'source_activity_id' = a.id::text
  );
