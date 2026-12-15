-- name: ListProjectFolders :many
SELECT * FROM project_folder
WHERE workspace_id = $1
ORDER BY LOWER(name), created_at;

-- name: ListFiledProjects :many
SELECT id, folder_id FROM project
WHERE workspace_id = $1 AND folder_id IS NOT NULL;

-- name: LockProjectFolderTree :exec
-- Serializes creating, moving and deleting folders within one workspace, so
-- a parent cannot vanish under a new child and two moves cannot together make
-- a cycle the check of each one misses.
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg('workspace_id')::uuid::text || ':project_folder_tree', 0));

-- name: GetProjectFolder :one
SELECT * FROM project_folder
WHERE id = $1 AND workspace_id = $2;

-- name: CreateProjectFolder :one
INSERT INTO project_folder (workspace_id, parent_id, name, creator_type, creator_id)
VALUES ($1, $2, $3, $4, $5)
RETURNING *;

-- name: RenameProjectFolder :one
UPDATE project_folder SET
    name = $3,
    updated_at = now()
WHERE id = $1 AND workspace_id = $2
RETURNING *;

-- name: MoveProjectFolder :one
UPDATE project_folder SET
    parent_id = sqlc.narg('parent_id'),
    updated_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
RETURNING *;

-- name: DeleteProjectFolder :one
-- Returns the folder's parent, where its contents move.
DELETE FROM project_folder
WHERE id = $1 AND workspace_id = $2
RETURNING parent_id;

-- name: ReparentProjectFolders :exec
UPDATE project_folder SET
    parent_id = sqlc.narg('to_parent_id'),
    updated_at = now()
WHERE workspace_id = sqlc.arg('workspace_id') AND parent_id = sqlc.arg('from_parent_id');

-- Filing a project is not an edit of the project, so none of these queries
-- touches updated_at (and with it the project's last activity).

-- name: RefileFolderProjects :exec
UPDATE project SET folder_id = sqlc.narg('to_folder_id')
WHERE workspace_id = sqlc.arg('workspace_id') AND folder_id = sqlc.arg('from_folder_id');

-- name: FileProject :execrows
-- Affects no row when the folder is not in the workspace.
UPDATE project SET folder_id = sqlc.arg('folder_id')
WHERE project.id = sqlc.arg('project_id') AND project.workspace_id = sqlc.arg('workspace_id')
  AND EXISTS (
    SELECT 1 FROM project_folder f
    WHERE f.id = sqlc.arg('folder_id') AND f.workspace_id = sqlc.arg('workspace_id')
  );

-- name: UnfileProject :exec
UPDATE project SET folder_id = NULL
WHERE id = $1 AND workspace_id = $2;
