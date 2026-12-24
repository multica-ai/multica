-- Skill Group CRUD

-- name: ListSkillGroupsByWorkspace :many
SELECT * FROM skill_group
WHERE workspace_id = $1
ORDER BY position ASC, LOWER(name) ASC, created_at ASC;

-- name: GetSkillGroupInWorkspace :one
SELECT * FROM skill_group
WHERE id = $1 AND workspace_id = $2;

-- name: LockSkillGroupInWorkspaceForShare :one
-- Write fence paired with DeleteSkillGroup so concurrent skill assignments
-- cannot leave a dangling group_id after a group is deleted.
SELECT id FROM skill_group
WHERE id = $1 AND workspace_id = $2
FOR KEY SHARE;

-- name: LockSkillGroupOrder :exec
-- Serializes position updates within one workspace without locking skills.
SELECT pg_advisory_xact_lock(hashtextextended($1::text || ':skill_group_order', 0));

-- name: CreateSkillGroup :one
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO skill_group (workspace_id, name, description, position, created_by)
SELECT
    @workspace_id,
    @name,
    @description,
    COALESCE((SELECT MAX(sg.position) + 1 FROM skill_group sg WHERE sg.workspace_id = @workspace_id), 0),
    sqlc.narg('created_by')
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = @workspace_id FOR KEY SHARE)
RETURNING *;

-- name: UpdateSkillGroup :one
UPDATE skill_group SET
    name = COALESCE(sqlc.narg('name'), name),
    description = COALESCE(sqlc.narg('description'), description),
    updated_at = now()
WHERE id = @id AND workspace_id = @workspace_id
RETURNING *;

-- name: UpdateSkillGroupPosition :exec
UPDATE skill_group SET
    position = @position,
    updated_at = now()
WHERE id = @id AND workspace_id = @workspace_id;

-- name: DeleteSkillGroup :one
-- Deleted first inside the teardown transaction so concurrent assignments taking
-- FOR KEY SHARE either see the row gone or commit before ClearSkillGroupFromSkills.
DELETE FROM skill_group
WHERE id = $1 AND workspace_id = $2
RETURNING id;

-- name: ClearSkillGroupFromSkills :exec
-- Filing a skill is not a content edit, so updated_at and revision stay untouched.
UPDATE skill
SET group_id = NULL
WHERE workspace_id = $1 AND group_id = $2;

-- name: AssignSkillsToGroup :many
-- Takes FOR KEY SHARE on the target group and leaves updated_at and revision untouched.
UPDATE skill
SET group_id = @group_id::uuid
WHERE skill.workspace_id = @workspace_id
  AND skill.id = ANY(@skill_ids::uuid[])
  AND EXISTS (
    SELECT 1 FROM skill_group g
    WHERE g.id = @group_id::uuid
      AND g.workspace_id = @workspace_id
    FOR KEY SHARE
  )
RETURNING skill.id;

-- name: UnassignSkillsFromGroup :many
UPDATE skill
SET group_id = NULL
WHERE skill.workspace_id = @workspace_id
  AND skill.id = ANY(@skill_ids::uuid[])
RETURNING skill.id;
