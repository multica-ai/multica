-- Skill CRUD

-- name: ListSkillSummariesByWorkspace :many
-- Same as ListSkillsByWorkspace but omits the SKILL.md `content` column. Used
-- by list endpoints (CLI table, web list page) where the body is never read;
-- shipping it everywhere blew up payload size on workspaces with many skills
-- and caused 15s CLI timeouts from high-latency regions (GH multica-ai/multica#2174).
SELECT id, workspace_id, name, description, config, created_by, created_at, updated_at,
       visibility, visible_to
FROM skill
WHERE workspace_id = $1
ORDER BY name ASC;

-- name: GetSkill :one
SELECT * FROM skill
WHERE id = $1;

-- name: ListSkillsByIDs :many
-- Batch variant of GetSkill scoped to a workspace so squad export loads all
-- bundled skill bodies in one round trip instead of one query per skill.
SELECT * FROM skill
WHERE workspace_id = $1
  AND id = ANY(sqlc.arg('skill_ids')::uuid[])
ORDER BY name ASC;

-- name: GetSkillInWorkspace :one
SELECT * FROM skill
WHERE id = $1 AND workspace_id = $2;

-- name: GetSkillByWorkspaceAndName :one
-- Used by skill import and runtime-local skill discovery to reuse a workspace
-- skill by name rather than violating UNIQUE(workspace_id, name).
SELECT * FROM skill
WHERE workspace_id = $1 AND name = $2;

-- name: CreateSkill :one
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO skill (workspace_id, name, description, content, config, created_by, visibility, visible_to)
SELECT $1, $2, $3, $4, $5, $6, @visibility, @visible_to::uuid[]
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
RETURNING *;

-- name: UpdateSkillAccess :one
-- Who may view the skill. Kept apart from UpdateSkill so content writes,
-- imports, refreshes and version restores never touch it.
UPDATE skill SET
    visibility = @visibility,
    visible_to = @visible_to::uuid[],
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: RemoveUserFromSkillVisibleTo :exec
-- A member leaving the workspace (or becoming a guest) loses every skill
-- grant there, so a later re-invite does not restore it.
UPDATE skill SET visible_to = array_remove(visible_to, @user_id::uuid)
WHERE workspace_id = @workspace_id AND @user_id::uuid = ANY(visible_to);

-- name: ListSkillAccessMemberIDs :many
-- The non-guest members among user_ids; validates a visible_to list.
SELECT user_id FROM member
WHERE workspace_id = @workspace_id
  AND user_id = ANY(@user_ids::uuid[])
  AND role <> 'guest';

-- name: UpdateSkill :one
UPDATE skill SET
    name = COALESCE(sqlc.narg('name'), name),
    description = COALESCE(sqlc.narg('description'), description),
    content = COALESCE(sqlc.narg('content'), content),
    config = COALESCE(sqlc.narg('config'), config),
    revision = revision + 1,
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: TouchSkill :one
-- Supporting-file writes change the skill as a whole, so they bump the parent's
-- updated_at and revision in the same transaction. Updating the row also takes
-- its lock, which serializes concurrent file writes on one skill with
-- UpdateSkill.
UPDATE skill SET updated_at = now(), revision = revision + 1
WHERE id = $1 AND workspace_id = $2
RETURNING *;

-- name: DeleteSkill :exec
-- Defense-in-depth: workspace_id is a SQL-layer tenant guard. See DeleteIssue.
-- skill_version has no FK, so the skill's history is removed in the same
-- statement. Run DeleteSkillDependents for the skill after this, in the same
-- transaction (MUL-11572).
WITH deleted_versions AS (
    DELETE FROM skill_version
    WHERE skill_version.skill_id = $1 AND skill_version.workspace_id = $2
)
DELETE FROM skill WHERE skill.id = $1 AND skill.workspace_id = $2;

-- Skill File CRUD

-- name: ListSkillFiles :many
SELECT * FROM skill_file
WHERE skill_id = $1
ORDER BY path ASC;

-- name: ListSkillFilesBySkillIDs :many
-- Batch variant of ListSkillFiles: loads every file for a set of skills in one
-- round trip so LoadAgentSkills doesn't issue one query per skill on the
-- task-claim hot path. Ordered by skill_id so the caller can group in a single
-- linear pass. Like ListSkillFiles it returns full file bodies — callers that
-- only need metadata must use ListSkillFileMetadata instead. Uses the
-- skill_file (skill_id, path) unique key.
SELECT * FROM skill_file
WHERE skill_id = ANY(sqlc.arg('skill_ids')::uuid[])
ORDER BY skill_id, path ASC;

-- name: ListTaskSkillFilesAndVersions :many
-- Read files and the latest history identity in the same snapshot. The
-- left joins preserve both fileless skills and skills without history.
SELECT s.id AS skill_id, s.revision, v.id AS revision_id,
       COALESCE(v.version, 0)::int AS skill_version,
       f.path, f.content
FROM skill s
LEFT JOIN LATERAL (
    SELECT sv.id, sv.version FROM skill_version sv
    WHERE sv.workspace_id = s.workspace_id AND sv.skill_id = s.id
      AND s.plugin_installation_id IS NULL
    ORDER BY sv.version DESC
    LIMIT 1
) v ON true
LEFT JOIN skill_file f ON f.skill_id = s.id
WHERE s.id = ANY(sqlc.arg('skill_ids')::uuid[])
  AND s.workspace_id = sqlc.arg('workspace_id')
ORDER BY s.id, f.path;

-- name: ListSkillFileMetadata :many
-- Metadata-only variant of ListSkillFiles: path, byte size and content hash
-- without the body. Same reason as ListSkillSummariesByWorkspace — a skill
-- whose supporting files total ~600KB cannot be listed at all when every row
-- carries its full content, and the one command that would show which file is
-- oversized was the command that timed out (GH multica-ai/multica#7498).
-- size/hash are computed in Postgres so the file bodies never leave it.
--
-- convert_to(content, 'UTF8'), never content::bytea: the cast runs the bytea
-- INPUT parser over the text, so it reads backslash escapes instead of taking
-- the bytes. A file containing `\x41` would hash as the single byte `A`, and
-- one containing a bare backslash — a regex `\d+`, a Windows path, a LaTeX
-- snippet — fails outright with "invalid input syntax for type bytea",
-- turning an ordinary skill into a 500 on this endpoint.
SELECT id, skill_id, path,
       octet_length(content)::bigint AS size,
       encode(sha256(convert_to(content, 'UTF8')), 'hex') AS content_hash,
       created_at, updated_at
FROM skill_file
WHERE skill_id = $1
ORDER BY path ASC;

-- name: GetSkillFile :one
SELECT * FROM skill_file
WHERE id = $1;

-- name: UpsertSkillFile :one
INSERT INTO skill_file (skill_id, path, content)
VALUES ($1, $2, $3)
ON CONFLICT (skill_id, path) DO UPDATE SET
    content = EXCLUDED.content,
    updated_at = now()
RETURNING *;

-- name: DeleteSkillFile :exec
DELETE FROM skill_file WHERE id = $1;

-- name: DeleteSkillFilesBySkill :exec
DELETE FROM skill_file WHERE skill_id = $1;

-- name: DeleteSkillDependents :exec
-- Replaces the ON DELETE CASCADE of skill_file.skill_id and agent_skill.skill_id
-- (MUL-11572). Run it after the skills are deleted, as its own statement:
-- the delete waits for a write that locked a skill (AddAgentSkill, or the
-- skill row lock every file write takes first), and only a later statement
-- sees what that write committed.
WITH deleted_files AS (
    DELETE FROM skill_file WHERE skill_file.skill_id = ANY(@skill_ids::uuid[])
)
DELETE FROM agent_skill WHERE agent_skill.skill_id = ANY(@skill_ids::uuid[]);

-- Agent-Skill junction

-- name: ListAgentSkills :many
SELECT s.* FROM skill s
JOIN agent_skill ask ON ask.skill_id = s.id
WHERE ask.agent_id = $1 AND ask.enabled = TRUE
ORDER BY s.name ASC;

-- name: ListAgentSkillsByIDs :many
-- Scoped variant of ListAgentSkills: the same junction predicate, narrowed to
-- a set of requested skill IDs. The skill-bundle resolve path asks for one
-- skill per request, so loading the agent's whole set there costs a full read
-- and hash of every skill on every request. The junction predicate is also the
-- authorization: an ID the agent does not have enabled simply returns no row,
-- which the caller reports as not-found.
SELECT s.* FROM skill s
JOIN agent_skill ask ON ask.skill_id = s.id
WHERE ask.agent_id = $1
  AND ask.enabled = TRUE
  AND s.id = ANY(sqlc.arg('skill_ids')::uuid[])
ORDER BY s.name ASC;

-- name: ListAgentSkillSummaries :many
-- Summary variant for the agent skills list endpoint — omits `content` for
-- the same reason as ListSkillSummariesByWorkspace.
SELECT s.id, s.workspace_id, s.name, s.description, s.config, s.created_by, s.created_at, s.updated_at, ask.enabled,
       s.visibility, s.visible_to
FROM skill s
JOIN agent_skill ask ON ask.skill_id = s.id
WHERE ask.agent_id = $1
ORDER BY s.name ASC;

-- name: ListAgentSkillNamesByAgentIDs :many
SELECT ask.agent_id, s.name
FROM agent_skill ask
JOIN skill s ON s.id = ask.skill_id
WHERE ask.agent_id = ANY(sqlc.arg('agent_ids')::uuid[])
  AND ask.enabled = TRUE
ORDER BY ask.agent_id, s.name ASC;

-- name: AddAgentSkill :exec
-- Neither agent_id nor skill_id has a foreign key to lean on (MUL-11572,
-- MUL-11575): the statement takes the FOR KEY SHARE locks on the agent and the
-- skill that the keys used to take, and adds nothing once either is gone; the
-- outcome is the one an add committed just before the delete would have had.
INSERT INTO agent_skill (agent_id, skill_id)
SELECT $1, $2
WHERE EXISTS (SELECT 1 FROM agent WHERE agent.id = $1 FOR KEY SHARE)
  AND EXISTS (SELECT 1 FROM skill WHERE skill.id = $2 FOR KEY SHARE)
ON CONFLICT DO NOTHING;

-- name: SetAgentSkillEnabled :execrows
UPDATE agent_skill
SET enabled = $3
WHERE agent_id = $1 AND skill_id = $2;

-- name: RemoveAgentSkill :exec
DELETE FROM agent_skill
WHERE agent_id = $1 AND skill_id = $2;

-- name: RemoveAgentSkillsNotIn :exec
-- Unbinds every skill not in keep_skill_ids. Bindings that stay are left
-- untouched, so their enabled flag survives a full replace. A NULL list is
-- treated as empty and removes everything.
DELETE FROM agent_skill
WHERE agent_id = @agent_id
  AND skill_id <> ALL(COALESCE(sqlc.narg('keep_skill_ids')::uuid[], '{}'::uuid[]));

-- name: ListAgentSkillIDs :many
-- Every skill bound to the agent, enabled or not.
SELECT skill_id FROM agent_skill WHERE agent_id = $1;

-- name: ListAgentSkillsByWorkspace :many
SELECT ask.agent_id, s.id, s.name, s.description, ask.enabled,
       s.created_by, s.visibility, s.visible_to
FROM agent_skill ask
JOIN skill s ON s.id = ask.skill_id
WHERE s.workspace_id = $1
ORDER BY s.name ASC;

-- name: ListAgentSkillSummariesByWorkspace :many
-- Agent list summary rows carry only each bound skill's id/name/enabled state;
-- the description is read from the skill itself and need not be de-TOASTed for
-- every list request.
SELECT ask.agent_id, s.id, s.name, ''::text AS description, ask.enabled,
       s.created_by, s.visibility, s.visible_to
FROM agent_skill ask
JOIN skill s ON s.id = ask.skill_id
WHERE s.workspace_id = $1
ORDER BY s.name ASC;

-- Skill versions

-- name: LockSkillForVersioning :one
-- Serializes version-number allocation for one skill. Every content write
-- takes this row lock inside its transaction before reading the latest
-- version, so concurrent writers cannot allocate the same number. The same
-- lock makes the base_revision check and the write that follows atomic.
SELECT * FROM skill WHERE id = $1 FOR UPDATE;

-- name: GetLatestSkillVersion :one
SELECT version, content_hash FROM skill_version
WHERE skill_id = $1
ORDER BY version DESC
LIMIT 1;

-- name: ListSkillVersionIdentities :many
-- A receipt can refer to an older version. Never load snapshot bodies.
SELECT id, skill_id, version FROM skill_version
WHERE workspace_id = @workspace_id AND id = ANY(@revision_ids::uuid[]);

-- name: CreateSkillVersion :one
INSERT INTO skill_version (
    workspace_id, skill_id, version, name, description, content, files,
    content_hash, source, restored_from_version, created_by, created_at
)
VALUES (
    @workspace_id, @skill_id, @version, @name, @description, @content, @files,
    @content_hash, @source, sqlc.narg('restored_from_version'), sqlc.narg('created_by'),
    COALESCE(sqlc.narg('created_at')::timestamptz, now())
)
RETURNING id, workspace_id, skill_id, version, name, source, restored_from_version, created_by, created_at;

-- name: ListSkillVersions :many
-- Metadata only: snapshots can be large, and the list never shows bodies.
SELECT id, workspace_id, skill_id, version, name, source, restored_from_version, created_by, created_at
FROM skill_version
WHERE skill_id = $1 AND workspace_id = $2
ORDER BY version DESC;

-- name: GetSkillVersion :one
SELECT * FROM skill_version
WHERE skill_id = $1 AND workspace_id = $2 AND version = $3;
