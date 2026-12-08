-- name: ListChatFolders :many
SELECT * FROM chat_folder
WHERE workspace_id = $1 AND creator_id = $2
ORDER BY created_at, id;

-- name: CreateChatFolder :one
INSERT INTO chat_folder (workspace_id, creator_id, name)
VALUES ($1, $2, $3)
RETURNING *;

-- name: LockActiveChatFolderCreator :one
-- Take this before the workspace lock to match account deletion's lock order.
SELECT id FROM "user" WHERE id = $1 AND deleted_at IS NULL FOR KEY SHARE;

-- name: RenameChatFolder :one
UPDATE chat_folder SET name = $1
WHERE id = $2 AND workspace_id = $3 AND creator_id = $4
RETURNING *;

-- name: DeleteChatFolder :execrows
DELETE FROM chat_folder WHERE id = $1 AND workspace_id = $2 AND creator_id = $3;

-- name: UnassignChatFolderSessions :exec
UPDATE chat_session SET folder_id = NULL
WHERE folder_id = $1 AND workspace_id = $2 AND creator_id = $3;

-- name: DeleteChatFoldersByWorkspace :exec
DELETE FROM chat_folder WHERE workspace_id = $1;

-- name: LockChatFolderForAssignment :one
SELECT id FROM chat_folder
WHERE id = $1 AND workspace_id = $2 AND creator_id = $3
FOR KEY SHARE;

-- name: AssignChatSessionFolder :one
UPDATE chat_session SET folder_id = sqlc.narg('folder_id')
WHERE id = $1 AND workspace_id = $2 AND creator_id = $3
RETURNING *;
