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
-- NO KEY UPDATE lock until its runtime row is committed; profile deletion
-- takes an UPDATE lock, then locks the profile's runtime rows. Whichever
-- starts first wins, so deletion cannot miss a runtime inserted from a stale
-- profile read.
--
-- the lock is also the serialization point for the profile's
-- active-bridge binding. A KEY SHARE lock would not do here: it is mutually
-- compatible with itself, so two concurrent DaemonRegister transactions for
-- one profile could both hold the lock, both see no online instance, and
-- both register online — double-claiming the profile's runs. NO KEY UPDATE
-- conflicts with itself (and with the delete path), so exactly one
-- registration transaction proceeds at a time and every fence read below it
-- (the online-instance check, the binding persist, the supersede) observes
-- the outcome of the winner instead of a pre-race snapshot.
SELECT * FROM runtime_profile
WHERE id = $1 AND workspace_id = $2
FOR NO KEY UPDATE;

-- name: LockRuntimeProfilesForRegistration :many
-- lock every profile a registration transaction will
-- touch — from runtimes and failed_profiles — up front, in deterministic id
-- order. The registration lock is FOR NO KEY UPDATE (self-conflicting), so a
-- multi-profile registration that locked profiles one-by-one in request order
-- could deadlock against a concurrent registration locking the same profiles
-- in the opposite order: each transaction holds one profile lock and blocks
-- on the other's, and one registration dies as the deadlock victim
-- (SQLSTATE 40P01). ORDER BY id makes the lock order global — every
-- registration acquires ascending profile ids — so wait graphs stay acyclic.
-- Locks taken here make the later per-profile re-locks inside
-- upsertRuntimeWithProfile (LockRuntimeProfileForRegistration) same-
-- transaction no-ops; the rows fetched here carry no fence state — callers
-- re-fetch per profile under their own lock.
SELECT * FROM runtime_profile
WHERE id = ANY(@ids::uuid[]) AND workspace_id = @workspace_id
ORDER BY id
FOR NO KEY UPDATE;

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

-- name: ProfileOnlineCloudInstanceDaemonID :one
-- a cloud-family profile has at most one active
-- bridge. Reports the daemon_id of an ONLINE cloud instance of the profile
-- other than the registering one, so a second daemon_id registering the same
-- profile can be rejected (409-class) instead of silently displacing the
-- registered bridge. Only an online instance fences: a crashed bridge whose
-- row the stale sweeper has since marked offline must not permanently block a
-- replacement from registering. Caller holds the profile's registration
-- lock (NO KEY UPDATE), so the read and the following upsert
-- are serialized.
SELECT daemon_id FROM agent_runtime
WHERE workspace_id = @workspace_id AND profile_id = @profile_id
  AND runtime_mode = 'cloud' AND status = 'online' AND daemon_id <> @daemon_id
LIMIT 1;

-- name: SetRuntimeProfileActiveDaemon :exec
-- persist the profile's registered active bridge daemon. Runs
-- inside the registration transaction while the profile row is held
-- FOR NO KEY UPDATE (LockRuntimeProfileForRegistration), so the write
-- serializes against every other fence reader: a concurrent registration
-- either waits and then supersedes this binding, or this registration wins
-- and the loser's fence check sees the binding first. Registration is the
-- only writer; there is no cleanup on deregistration — the next
-- registration supersedes the binding, and the heartbeat/claim gates refuse
-- a superseded bridge until then.
UPDATE runtime_profile
SET active_daemon_id = @daemon_id, updated_at = now()
WHERE id = @id AND workspace_id = @workspace_id;

-- name: MarkProfileInstancesOfflineForDaemon :many
-- during a takeover, force the daemon being displaced's ONLINE
-- instances of this profile offline. Runs inside the registration
-- transaction while the profile row is held FOR NO KEY UPDATE, immediately
-- before the binding is persisted, so a superseded bridge cannot survive the
-- takeover as a live row: between the displaced daemon's last heartbeat and
-- the new registration, no online row of the old daemon remains. The fence
-- check that runs just before this (ProfileOnlineCloudInstanceDaemonID)
-- already proved the registering daemon owns the profile, so matching rows
-- belong to the daemon being displaced. Cross-table query: lives here beside
-- the binding write that motivates it.
UPDATE agent_runtime
SET status = 'offline', updated_at = now()
WHERE workspace_id = @workspace_id AND profile_id = @profile_id
  AND daemon_id = @superseded_daemon_id AND status = 'online'
RETURNING id;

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
-- Active (non-archived) agents bound to any runtime instance of this profile.
-- The profile-delete path uses this to refuse deletion (409) while agents
-- still depend on it, mirroring the runtime-delete guard.
--
-- It returns the rows rather than a count because the refusal has to name
-- them: a profile spans every machine that registered it, so the agents
-- blocking the delete are routinely bound to a different machine than the one
-- the user was trying to clean up, and a bare count gives them no way to tell
-- (GH #8456). Carrying the runtime is what lets the message say which machine.
--
-- User agents only (kind = 'user'), the same set ListActiveAgentsByRuntime
-- guards the single-runtime delete with. System agents are the hidden Agent
-- Builder carriers: runtime-local infrastructure that TeardownRuntime deletes
-- together with their sessions, drafts and pending restores. Counting them here
-- made a profile undeletable whenever an AI agent-creation flow had ever run on
-- one of its runtimes, because a carrier outlives its session (archiving the
-- session after the agent is created leaves the carrier active) and the session
-- is then hidden from every surface that could release it (GH #9762).
--
-- system_key rides along because it, not kind, decides what the user can
-- actually do about a blocker. Mika is kind='user' with system_key='mika' and
-- gets its own remedy clause.
--
-- Bounded on purpose. The caller only needs to know that blockers exist, name a
-- few, and report how many there are — it never needs every row. This runs
-- inside the delete transaction while profile, runtime and agent rows are
-- locked, and the response is buffered whole before it is written, so an
-- unbounded read here would make both the time under lock and the response body
-- grow with the number of agents a profile has accumulated across machines.
--
-- The per-class counts are what let the refusal stay correct while bounded.
-- Rows are ordered by machine and name, so which blockers land inside the LIMIT
-- is arbitrary with respect to class: twenty ordinary agents can push the one
-- Mika to position 21. A message whose advice came from the visible rows would
-- then tell the user to archive all of them — the unactionable instruction this
-- whole change removes, just deferred. So the recovery paths are chosen from
-- these counts and only the names come from the rows.
--
-- Every count is a window function over the pre-LIMIT result, so they stay
-- exact no matter how small max_rows is. blocker_class is emitted per row as
-- well, giving the classification one definition that the Go classifier is
-- pinned against in tests.
WITH blockers AS (
    SELECT
        a.id,
        a.name,
        a.kind,
        a.system_key,
        ar.id AS runtime_id,
        ar.name AS runtime_name,
        ar.custom_name AS runtime_custom_name,
        ar.status AS runtime_status,
        CASE
            WHEN a.system_key IS NULL OR btrim(a.system_key) = '' THEN 'user'
            WHEN btrim(a.system_key) = 'mika' THEN 'mika'
            ELSE 'other_system'
        END AS blocker_class
    FROM agent a
    JOIN agent_runtime ar ON ar.id = a.runtime_id
    WHERE ar.profile_id = $1 AND ar.workspace_id = $2
      AND a.archived_at IS NULL AND a.kind = 'user'
)
SELECT
    id,
    name,
    kind,
    system_key,
    runtime_id,
    runtime_name,
    runtime_custom_name,
    runtime_status,
    blocker_class,
    count(*) OVER () AS total_count,
    count(*) FILTER (WHERE blocker_class = 'user') OVER () AS user_count,
    count(*) FILTER (WHERE blocker_class = 'mika') OVER () AS mika_count,
    count(*) FILTER (WHERE blocker_class = 'other_system') OVER () AS other_system_count
FROM blockers
ORDER BY runtime_name ASC, name ASC
LIMIT @max_rows::int;

-- name: ListAgentRuntimeIDsByProfile :many
-- Enumerates the runtime instance rows registered against a profile. The
-- profile-delete cascade walks these so it can run the same archived-agent /
-- archived-squad / autopilot teardown the runtime-delete path uses before
-- removing each runtime row — agent.runtime_id is ON DELETE RESTRICT, so a
-- bare delete would 500 whenever an archived agent still references the row.
-- Keep these rows stable while allowing in-flight enqueue to finish before
-- the teardown upgrades the locks.
SELECT id FROM agent_runtime
WHERE profile_id = $1 AND workspace_id = $2
ORDER BY id
FOR NO KEY UPDATE;
