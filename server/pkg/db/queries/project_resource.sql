-- name: ListProjectResources :many
SELECT * FROM project_resource
WHERE project_id = $1
ORDER BY position ASC, created_at ASC;

-- name: ListProjectResourcesInWorkspace :many
-- Workspace-scoped read for the daemon claim path. project_resource carries its
-- own workspace_id, so a corrupt project reference cannot pull another tenant's
-- repository URLs or local paths into a claim response.
SELECT * FROM project_resource
WHERE project_id = $1 AND workspace_id = $2
ORDER BY position ASC, created_at ASC;

-- name: GetProjectResourceInWorkspace :one
SELECT * FROM project_resource
WHERE id = $1 AND workspace_id = $2;

-- name: GetProjectResourceInWorkspaceForUpdate :one
-- Same row as GetProjectResourceInWorkspace, but takes a row lock held until
-- the caller's transaction ends, serializing the read-decide-write flow in
-- UpdateProjectResource against competing partial updates (#9238).
SELECT * FROM project_resource
WHERE id = $1 AND workspace_id = $2
FOR UPDATE;

-- name: CreateProjectResource :one
INSERT INTO project_resource (
    project_id, workspace_id, resource_type, resource_ref, label, position, created_by
) VALUES (
    $1, $2, $3, $4, $5, $6, $7
) RETURNING *;

-- name: UpdateProjectResource :one
UPDATE project_resource
SET resource_ref = $2,
    label        = $3,
    position     = $4
WHERE id = $1
RETURNING *;

-- name: DeleteProjectResource :exec
DELETE FROM project_resource WHERE id = $1;

-- name: CountProjectResources :one
SELECT count(*) FROM project_resource WHERE project_id = $1;

-- name: GetProjectResourceCounts :many
SELECT project_id, count(*)::bigint AS resource_count
FROM project_resource
WHERE project_id = ANY(sqlc.arg('project_ids')::uuid[])
GROUP BY project_id;

-- name: MigrateLocalDirectoryDaemonID :execrows
-- Legacy runtime merge: this machine re-registered under a new daemon_id, so
-- every local_directory binding that still names a prior id would stop
-- resolving at claim time and silently run tasks in an Agent Host scratch
-- workspace (the session lists under Chats, not the project). Re-point the ref
-- inside the merge transaction, keeping local_path / label / execution_mode
-- byte-identical — only the identity field moves.
--
-- Daemon-scoped uniqueness: a project holds at most one local_directory per
-- daemon. A project that already has a binding for the new id keeps it — that
-- is the user's newest choice — and the stale row is left untouched rather
-- than rewritten onto a path the user may have deliberately moved away from.
-- The new-id comparison is an exact string match, not LOWER(): it must use the
-- same predicate as the claim path (findLocalDirectoryAssignment) and the write
-- path's uniqueness check (findLocalDirectoryConflict), otherwise a project
-- holding a case variant of the new id would look "already migrated", the
-- rewrite would be skipped, and neither binding would resolve.
--
-- Ownership fence: legacy_daemon_ids are client-supplied, so they are a lookup
-- hint, never proof of ownership (MUL-8154); the merge proves only that the
-- runtime row it folds in belongs to the caller. unique (workspace_id,
-- daemon_id, provider) is case-sensitive, so another owner's runtime row can
-- coexist under a case-only variant of the same id and the LOWER() match above
-- crosses that bound. Rewriting a binding off a caller-controlled hint would
-- let that caller re-point someone else's project at their own daemon_id, so
-- the rewrite is skipped whenever any runtime row for the legacy id belongs to
-- another owner. owner_id IS NULL (a non-personal daemon) counts as "not mine"
-- too: skipping only defers the migration, which the next registration retries.
--
-- Case-variant tie-break: project_resource uniqueness is case-sensitive
-- (findLocalDirectoryConflict compares daemon_id exactly), so a project can
-- legitimately hold `LegacyHost` and `legacyhost` side by side. Rewriting both
-- onto the same new id would make the claim path reject the whole project with
-- "multiple local_directory resources for this daemon" — worse than the stale
-- binding this migration exists to fix. Migrate only the lowest-id row; the
-- rest stay exactly as they were (they already do not resolve) and the new-id
-- guard above keeps re-runs idempotent.
UPDATE project_resource AS pr
SET resource_ref = jsonb_set(pr.resource_ref, '{daemon_id}', to_jsonb(sqlc.arg('new_daemon_id')::text), false)
WHERE pr.workspace_id = sqlc.arg('workspace_id')
  AND pr.resource_type = 'local_directory'
  AND lower(pr.resource_ref->>'daemon_id') = lower(sqlc.arg('old_daemon_id')::text)
  AND NOT EXISTS (
    SELECT 1 FROM project_resource AS other
    WHERE other.project_id = pr.project_id
      AND other.resource_type = 'local_directory'
      AND other.id <> pr.id
      AND other.resource_ref->>'daemon_id' = sqlc.arg('new_daemon_id')::text
  )
  AND NOT EXISTS (
    SELECT 1 FROM project_resource AS earlier
    WHERE earlier.project_id = pr.project_id
      AND earlier.resource_type = 'local_directory'
      AND earlier.id < pr.id
      AND lower(earlier.resource_ref->>'daemon_id') = lower(sqlc.arg('old_daemon_id')::text)
  )
  AND NOT EXISTS (
    SELECT 1 FROM agent_runtime AS owned_elsewhere
    WHERE owned_elsewhere.workspace_id = pr.workspace_id
      AND lower(owned_elsewhere.daemon_id) = lower(sqlc.arg('old_daemon_id')::text)
      AND owned_elsewhere.owner_id IS DISTINCT FROM sqlc.arg('caller_owner_id')::uuid
  );

-- name: CountStaleLocalDirectoryBindingsByDaemonID :one
-- Observation only, used when a legacy id has no runtime row left to merge:
-- runtime GC deletes rows that stayed offline for a week, and project_resource
-- carries no foreign key to agent_runtime, so a machine that upgrades after GC
-- leaves its bindings naming a dead daemon_id — the daemon falls back to an
-- Agent Host scratch workspace and the merge has nothing trustworthy to
-- rewrite them to. Counting them is what lets registration say the bindings
-- are stuck instead of staying silent. Case-insensitive for the same reason
-- the runtime lookup is: the stored id may be any casing of the legacy hint.
SELECT count(*) FROM project_resource
WHERE workspace_id = sqlc.arg('workspace_id')
  AND resource_type = 'local_directory'
  AND lower(resource_ref->>'daemon_id') = lower(sqlc.arg('daemon_id')::text);
