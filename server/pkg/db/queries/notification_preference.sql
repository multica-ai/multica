-- name: GetNotificationPreference :one
SELECT * FROM notification_preference
WHERE workspace_id = $1 AND user_id = $2;

-- name: UpsertNotificationPreference :one
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO notification_preference (workspace_id, user_id, preferences)
SELECT $1, $2, $3
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
ON CONFLICT (workspace_id, user_id)
-- A legacy PUT replaces notification settings, not the first-result receipt.
DO UPDATE SET preferences = EXCLUDED.preferences || CASE
    WHEN notification_preference.preferences ? 'first_result_shown' THEN '{"first_result_shown":"yes"}'::jsonb
    ELSE '{}'::jsonb END, updated_at = now()
RETURNING *;

-- name: ClaimFirstResultNotice :execrows
-- Only one foreground client can show this notice for a member and workspace.
INSERT INTO notification_preference (workspace_id, user_id, preferences)
SELECT $1, $2, '{"first_result_shown":"yes"}'::jsonb
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
ON CONFLICT (workspace_id, user_id)
DO UPDATE SET preferences = notification_preference.preferences || EXCLUDED.preferences, updated_at = now()
WHERE NOT (notification_preference.preferences ? 'first_result_shown');

-- name: PatchNotificationPreference :one
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO notification_preference (workspace_id, user_id, preferences)
SELECT $1, $2, $3
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
ON CONFLICT (workspace_id, user_id)
DO UPDATE SET
    preferences = notification_preference.preferences || EXCLUDED.preferences,
    updated_at = now()
RETURNING *;

-- name: ResolveAutoArchivePrompt :exec
-- Answers the one-time auto-archive question in every workspace where the
-- user still has it pending: merges their choice and drops the marker.
UPDATE notification_preference
SET preferences = (preferences - 'auto_archive_prompt') || sqlc.arg('preferences')::jsonb,
    updated_at = now()
WHERE user_id = sqlc.arg('user_id')
  AND preferences ->> 'auto_archive_prompt' IS NOT NULL;

-- name: ListNotificationPreferencesByUsers :many
SELECT * FROM notification_preference
WHERE workspace_id = $1 AND user_id = ANY(sqlc.arg('user_ids')::uuid[]);
