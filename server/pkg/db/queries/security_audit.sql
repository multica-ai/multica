-- name: InsertSecurityAuditEvent :exec
-- Severity is raised to high when escalate_on_new_ip is set and the actor's
-- address (ip_key) is new in the row's scope (the workspace, or the account
-- for account-level rows such as a PAT not bound to a workspace): not seen
-- there before the last 24 hours while another address was (the cold-start
-- guard). Account sightings are kept under the all-zero workspace id.
-- actor_email falls back to the member's current email so callers do not need
-- a separate lookup; the value is a snapshot and is cleared when the account
-- is deleted.
INSERT INTO security_audit_event (
    id, occurred_at, workspace_id, actor_type, actor_id, actor_email,
    credential_type, credential_ref, action, target_type, target_id,
    target_label, outcome, severity, client_ip, remote_addr, user_agent,
    client_platform, client_version, request_id, details
) VALUES (
    COALESCE(sqlc.narg(id)::uuid, gen_random_uuid()), now(), sqlc.narg(workspace_id), sqlc.arg(actor_type), sqlc.narg(actor_id),
    COALESCE(
        sqlc.narg(actor_email)::text,
        CASE WHEN sqlc.arg(actor_type) = 'member'
             THEN (SELECT u.email FROM "user" u WHERE u.id = sqlc.narg(actor_id))
        END
    ),
    sqlc.narg(credential_type), sqlc.narg(credential_ref), sqlc.arg(action), sqlc.narg(target_type),
    sqlc.narg(target_id), sqlc.narg(target_label), sqlc.arg(outcome),
    CASE WHEN sqlc.arg(escalate_on_new_ip)::boolean
              AND sqlc.narg(actor_id)::uuid IS NOT NULL
              AND (sqlc.narg(ip_key)::text IS NOT NULL
          AND NOT EXISTS (SELECT 1 FROM security_seen_ip s
                          WHERE s.user_id = sqlc.narg(actor_id)::uuid
                            AND s.workspace_id = COALESCE(sqlc.narg(workspace_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
                            AND s.ip_key = sqlc.narg(ip_key)::text AND s.first_seen_at < now() - interval '24 hours')
          AND EXISTS (SELECT 1 FROM security_seen_ip s
                      WHERE s.user_id = sqlc.narg(actor_id)::uuid
                        AND s.workspace_id = COALESCE(sqlc.narg(workspace_id)::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
                        AND s.ip_key <> sqlc.narg(ip_key)::text AND s.first_seen_at < now() - interval '24 hours'))
         THEN 'high' ELSE sqlc.arg(severity)::text END,
    sqlc.narg(client_ip), sqlc.narg(remote_addr), sqlc.narg(user_agent), sqlc.narg(client_platform),
    sqlc.narg(client_version), sqlc.narg(request_id), sqlc.arg(details)
);

-- name: InsertAgentInvokedAuditEvent :exec
-- Records one agent invocation. Workspace, agent name and agent owner come
-- from the agent row so every enqueue path writes the same shape with one
-- statement. A missing agent writes nothing. Invoking an agent is a
-- sensitive action, so it is high severity from a new address.
INSERT INTO security_audit_event (
    id, occurred_at, workspace_id, actor_type, actor_id, actor_email,
    credential_type, credential_ref, action, target_type, target_id,
    target_label, outcome, severity, client_ip, remote_addr, user_agent,
    client_platform, client_version, request_id, details
)
SELECT
    COALESCE(sqlc.narg(id)::uuid, gen_random_uuid()), now(), a.workspace_id,
    CASE WHEN sqlc.narg(actor_id)::uuid IS NULL THEN 'system' ELSE 'member' END,
    sqlc.narg(actor_id)::uuid,
    (SELECT u.email FROM "user" u WHERE u.id = sqlc.narg(actor_id)::uuid),
    sqlc.narg(credential_type), sqlc.narg(credential_ref), 'agent.invoked', 'agent', a.id::text,
    a.name, 'success',
    CASE WHEN sqlc.narg(actor_id)::uuid IS NOT NULL
              AND (sqlc.narg(ip_key)::text IS NOT NULL
          AND NOT EXISTS (SELECT 1 FROM security_seen_ip s
                          WHERE s.user_id = sqlc.narg(actor_id)::uuid AND s.workspace_id = a.workspace_id
                            AND s.ip_key = sqlc.narg(ip_key)::text AND s.first_seen_at < now() - interval '24 hours')
          AND EXISTS (SELECT 1 FROM security_seen_ip s
                      WHERE s.user_id = sqlc.narg(actor_id)::uuid AND s.workspace_id = a.workspace_id
                        AND s.ip_key <> sqlc.narg(ip_key)::text AND s.first_seen_at < now() - interval '24 hours'))
         THEN 'high' ELSE 'info' END,
    sqlc.narg(client_ip), sqlc.narg(remote_addr), sqlc.narg(user_agent), sqlc.narg(client_platform),
    sqlc.narg(client_version), sqlc.narg(request_id),
    sqlc.arg(details)::jsonb || jsonb_build_object(
        'agent_owner_id', a.owner_id,
        'initiator_is_owner', (sqlc.narg(actor_id)::uuid IS NOT NULL AND a.owner_id IS NOT DISTINCT FROM sqlc.narg(actor_id)::uuid)
    )
FROM agent a
WHERE a.id = sqlc.arg(agent_id);

-- name: ListAccountSecurityAuditEvents :many
-- One user's own security events, newest first: everything account-level
-- (sign-ins, account credentials) plus the credential events they performed
-- inside a workspace (a PAT bound to one, an MCP OAuth grant), which are
-- theirs whichever workspace holds the row.
SELECT * FROM security_audit_event e
WHERE e.actor_id = sqlc.arg(user_id)
  AND (e.workspace_id IS NULL OR split_part(e.action, '.', 1) = 'credential')
  AND (sqlc.narg(cursor_at)::timestamptz IS NULL
       OR (e.occurred_at, e.id) < (sqlc.narg(cursor_at)::timestamptz, sqlc.narg(cursor_id)::uuid))
ORDER BY e.occurred_at DESC, e.id DESC
LIMIT sqlc.arg(page_limit);

-- name: PruneSecurityAuditEvents :one
-- Retention pruning through the owner-run maintenance function, which reads
-- the retention policy itself (migration 1055).
SELECT security_audit_prune(sqlc.arg(batch_size)::integer)::bigint AS deleted;

-- name: ForgetSecurityAuditUser :one
-- Account deletion cleanup: clears the personal snapshots of a deleted
-- account's rows and of rows about it (migration 1055).
SELECT security_audit_forget_user(sqlc.arg(user_id)::uuid)::bigint AS cleared;

-- name: UpsertSecuritySeenIP :one
-- Returns true when this is the first sighting of ip_key for the user in the
-- scope. last_seen_at is refreshed at most hourly.
INSERT INTO security_seen_ip AS s (user_id, workspace_id, ip_key)
VALUES (sqlc.arg(user_id), sqlc.arg(workspace_id), sqlc.arg(ip_key))
ON CONFLICT (user_id, workspace_id, ip_key) DO UPDATE
    SET last_seen_at = now()
    WHERE s.last_seen_at < now() - interval '1 hour'
RETURNING (xmax = 0)::boolean AS inserted;

-- name: HasEstablishedSecuritySeenIP :one
-- Cold-start guard: a new address only counts as "new" when the user already
-- has another address in the scope first seen more than 24 hours ago.
SELECT EXISTS (
    SELECT 1 FROM security_seen_ip
    WHERE user_id = sqlc.arg(user_id)
      AND workspace_id = sqlc.arg(workspace_id)
      AND ip_key <> sqlc.arg(ip_key)
      AND first_seen_at < now() - interval '24 hours'
)::boolean AS established;

-- name: GetSecuritySeenIP :one
SELECT * FROM security_seen_ip
WHERE user_id = sqlc.arg(user_id) AND workspace_id = sqlc.arg(workspace_id) AND ip_key = sqlc.arg(ip_key);

-- name: DeleteSecuritySeenIPsByUser :exec
DELETE FROM security_seen_ip WHERE user_id = sqlc.arg(user_id);

-- name: DeleteSecuritySeenIPsByWorkspace :exec
DELETE FROM security_seen_ip WHERE workspace_id = sqlc.arg(workspace_id);

-- name: SecurityAuditSavepoint :exec
-- Isolates an audit write inside the caller's transaction: a failed write
-- rolls back to here instead of aborting the transaction.
SAVEPOINT security_audit_write;

-- name: SecurityAuditReleaseSavepoint :exec
RELEASE SAVEPOINT security_audit_write;

-- name: SecurityAuditRollbackSavepoint :exec
ROLLBACK TO SAVEPOINT security_audit_write;
