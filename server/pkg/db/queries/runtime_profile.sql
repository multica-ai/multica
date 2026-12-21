-- Custom Runtime profiles, bound to one daemon in a workspace.
-- See migrations 120 and 674. Relational integrity (workspace,
-- created_by) is enforced in the application layer — there are no DB FKs.

-- name: CreateRuntimeProfile :one
INSERT INTO runtime_profile (
    workspace_id,
    display_name,
    protocol_family,
    command_name,
    description,
    fixed_args,
    visibility,
    created_by,
    enabled,
    runtime_type,
    daemon_id
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
RETURNING *;

-- name: GetRuntimeProfile :one
SELECT * FROM runtime_profile
WHERE id = $1;

-- name: GetRuntimeProfileForWorkspace :one
SELECT * FROM runtime_profile
WHERE id = $1 AND workspace_id = $2;

-- name: LockRuntimeProfileForRegistration :one
-- Serializes daemon registration with profile deletion. Registration holds a
-- KEY SHARE lock until its runtime row is committed; profile deletion takes an
-- UPDATE lock, then locks the profile's runtime rows. Whichever starts first
-- wins, so deletion cannot miss a runtime inserted from a stale profile read.
SELECT * FROM runtime_profile
WHERE id = $1 AND workspace_id = $2
FOR KEY SHARE;

-- name: LockRuntimeProfileForDelete :one
-- See LockRuntimeProfileForRegistration. The stronger lock prevents a daemon
-- from registering another instance between the delete plan and commit.
SELECT * FROM runtime_profile
WHERE id = $1 AND workspace_id = $2
FOR UPDATE;

-- name: ListRuntimeProfiles :many
SELECT * FROM runtime_profile
WHERE workspace_id = $1
ORDER BY created_at ASC;

-- name: ListEnabledRuntimeProfilesForDaemon :many
-- Legacy profiles may refresh existing instances, but cannot spread further.
SELECT p.* FROM runtime_profile p
WHERE p.workspace_id = @workspace_id AND p.enabled = true
  AND (p.daemon_id = @daemon_id OR (p.daemon_id IS NULL AND EXISTS (
    SELECT 1 FROM agent_runtime ar
    WHERE ar.workspace_id = p.workspace_id AND ar.profile_id = p.id
      AND ar.daemon_id = @daemon_id
  )))
ORDER BY p.created_at ASC;

-- name: ListEnabledRuntimeProfilesForOwner :many
-- Older PAT daemons do not send their machine ID. Registration still enforces
-- the profile's machine binding, so returning this owner's set cannot copy it.
SELECT p.* FROM runtime_profile p
WHERE p.workspace_id = @workspace_id AND p.enabled = true
  AND (p.created_by = @owner_id OR EXISTS (
    SELECT 1 FROM agent_runtime ar
    WHERE ar.workspace_id = p.workspace_id AND ar.owner_id = @owner_id
      AND ((p.daemon_id IS NOT NULL AND ar.daemon_id = p.daemon_id)
        OR (p.daemon_id IS NULL AND ar.profile_id = p.id))
  ))
ORDER BY p.created_at ASC;

-- name: RuntimeProfileHasDaemonInstance :one
SELECT EXISTS (
  SELECT 1 FROM agent_runtime
  WHERE workspace_id = @workspace_id AND profile_id = @profile_id AND daemon_id = @daemon_id
) AS present;

-- name: ListRuntimeProfileMachines :many
-- A bounded result lets older clients infer an unambiguous machine.
SELECT DISTINCT daemon_id FROM agent_runtime
WHERE workspace_id = @workspace_id AND runtime_mode = 'local'
  AND daemon_id IS NOT NULL AND daemon_id <> ''
  AND (sqlc.narg('owner_id')::uuid IS NULL OR owner_id = sqlc.narg('owner_id')::uuid)
  AND (sqlc.narg('daemon_id')::text IS NULL OR daemon_id = sqlc.narg('daemon_id')::text)
LIMIT 2;

-- name: UpdateRuntimeProfile :one
-- Partial update via COALESCE: NULL args leave the column unchanged. The
-- protocol_family is intentionally NOT updatable — changing the underlying
-- backend of an existing profile would silently repoint every agent bound to
-- it onto a different protocol; callers create a new profile instead.
UPDATE runtime_profile
SET display_name = COALESCE(sqlc.narg('display_name'), display_name),
    command_name = COALESCE(sqlc.narg('command_name'), command_name),
    description  = COALESCE(sqlc.narg('description'), description),
    fixed_args   = COALESCE(sqlc.narg('fixed_args'), fixed_args),
    visibility   = COALESCE(sqlc.narg('visibility'), visibility),
    enabled      = COALESCE(sqlc.narg('enabled'), enabled),
    daemon_id    = COALESCE(sqlc.narg('daemon_id'), daemon_id),
    updated_at   = now()
WHERE id = @id AND workspace_id = @workspace_id
RETURNING *;

-- name: DeleteRuntimeProfile :exec
DELETE FROM runtime_profile
WHERE id = $1 AND workspace_id = $2;

-- name: DeleteAgentRuntimesByProfile :many
-- Application-layer cascade: migration 120 dropped the DB ON DELETE CASCADE, so
-- the profile-delete path must remove the profile's registered runtime
-- instances itself. Returns the deleted rows so the caller can broadcast /
-- audit. Runs inside the same transaction as DeleteRuntimeProfile.
WITH deleted_rate_limits AS (
    DELETE FROM runtime_rate_limit
    WHERE runtime_rate_limit.runtime_id IN (
        SELECT profile_runtime.id FROM agent_runtime AS profile_runtime
        WHERE profile_runtime.profile_id = $1 AND profile_runtime.workspace_id = $2
    )
)
DELETE FROM agent_runtime
WHERE agent_runtime.profile_id = $1 AND agent_runtime.workspace_id = $2
RETURNING id, workspace_id, owner_id, daemon_id, provider;

-- name: ListActiveAgentsByProfile :many
-- Active (non-archived) user agents bound to any runtime instance of this
-- profile. The profile-delete path uses this to refuse deletion (409) while
-- agents still depend on it, mirroring the runtime-delete guard.
--
-- User agents only (kind = 'user'), the same set ListActiveAgentsByRuntime
-- guards the single-runtime delete with. System agents are the hidden Agent
-- Builder carriers: runtime-local infrastructure that TeardownRuntime deletes
-- together with their sessions, drafts and pending restores (GH #9762).
--
-- Bounded on purpose; total_count is computed over the pre-LIMIT result so
-- the refusal always reports the exact number of blocking agents.
SELECT
    a.id,
    a.name,
    a.kind,
    ar.id AS runtime_id,
    ar.name AS runtime_name,
    ar.custom_name AS runtime_custom_name,
    ar.status AS runtime_status,
    count(*) OVER () AS total_count
FROM agent a
JOIN agent_runtime ar ON ar.id = a.runtime_id
WHERE ar.profile_id = $1 AND ar.workspace_id = $2
  AND a.archived_at IS NULL AND a.kind = 'user'
ORDER BY ar.name ASC, a.name ASC
LIMIT @max_rows::int;

-- name: ListAgentRuntimeIDsByProfile :many
-- Enumerates the runtime instance rows registered against a profile. The
-- profile-delete cascade walks these so it can run the same archived-agent /
-- archived-squad / autopilot teardown the runtime-delete path uses before
-- removing each runtime row — agent.runtime_id is ON DELETE RESTRICT, so a
-- bare delete would 500 whenever an archived agent still references the row.
SELECT id FROM agent_runtime
WHERE profile_id = $1 AND workspace_id = $2
ORDER BY id
FOR UPDATE;
