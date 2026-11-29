-- name: ListTelegramMenuMembers :many
SELECT b.multica_user_id AS user_id, u.name, u.avatar_url, b.bound_at, b.channel_user_id
FROM channel_user_binding b
JOIN member m ON m.workspace_id = b.workspace_id AND m.user_id = b.multica_user_id
JOIN "user" u ON u.id = b.multica_user_id
WHERE b.workspace_id = $1 AND b.installation_id = $2 AND b.channel_type = 'telegram'
  AND m.role IN ('owner', 'admin', 'member', 'guest')
ORDER BY u.name, b.multica_user_id, b.channel_user_id;

-- name: LockTelegramMenuInstallation :one
SELECT * FROM channel_installation
WHERE workspace_id = $1 AND agent_id = $2 AND channel_type = 'telegram'
FOR UPDATE;

-- name: SetTelegramMenu :exec
UPDATE channel_installation
SET config = jsonb_set(config, '{menu}', sqlc.arg(menu)::jsonb), updated_at = now()
WHERE id = $1 AND workspace_id = $2 AND channel_type = 'telegram';

-- name: ListTelegramMemberMenuTargets :many
SELECT ci.id AS installation_id, ci.config, b.channel_user_id
FROM channel_installation ci
JOIN channel_user_binding b ON b.installation_id = ci.id AND b.workspace_id = ci.workspace_id
WHERE ci.workspace_id = $1 AND b.multica_user_id = $2
  AND ci.channel_type = 'telegram' AND ci.status = 'active';
