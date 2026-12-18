-- name: UpdateSquadHandoffLimits :one
-- Changes only the guard overrides the request named (set_*), against the row
-- as it is at write time, so concurrent updates of the other field survive.
-- A NULL value inherits the workspace setting.
UPDATE squad SET
    handoff_round_limit = CASE WHEN sqlc.arg('set_round')::boolean THEN sqlc.narg('handoff_round_limit')::integer ELSE handoff_round_limit END,
    handoff_daily_limit = CASE WHEN sqlc.arg('set_daily')::boolean THEN sqlc.narg('handoff_daily_limit')::integer ELSE handoff_daily_limit END,
    updated_at = now()
WHERE id = @id AND workspace_id = @workspace_id
RETURNING *;

-- name: ListSquadHandoffsBefore :many
-- The next page of squad handoff records older than (before_at, before_id),
-- newest first, for following a round streak past the first page.
SELECT * FROM activity_log
WHERE issue_id = @issue_id
  AND action = 'squad_handoff'
  AND (created_at, id) < (sqlc.arg('before_at')::timestamptz, sqlc.arg('before_id')::uuid)
ORDER BY created_at DESC, id DESC
LIMIT @row_limit;

-- name: UpdateWorkspaceSquadHandoffLimits :one
-- Changes only the named squad handoff keys inside the workspace settings, in
-- one statement against the current row, so concurrent edits of the other
-- key or of unrelated settings are kept. remove_keys clears (inherit the
-- default); set_values sets. Empty settings (SQL or JSON null) start as an
-- empty object. Settings of any other non-object shape (the full settings
-- write accepts any JSON) cannot be merged without losing them, so the row is
-- left alone and no row is returned.
UPDATE workspace SET
    settings = (CASE WHEN settings IS NULL OR jsonb_typeof(settings) = 'null' THEN '{}'::jsonb ELSE settings END
                - sqlc.arg('remove_keys')::text[]) || sqlc.arg('set_values')::jsonb,
    updated_at = now()
WHERE id = @id
  AND (settings IS NULL OR jsonb_typeof(settings) IN ('object', 'null'))
RETURNING *;

-- name: LockWorkspaceSettings :one
-- Reads the settings a full settings write is about to replace, holding the
-- row (same lock strength as that UPDATE) until the write's transaction ends.
SELECT settings FROM workspace WHERE id = @id FOR NO KEY UPDATE;
