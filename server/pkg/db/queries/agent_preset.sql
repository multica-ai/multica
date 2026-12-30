-- Agent presets: named layers of agent settings (migration 881). No DB FKs;
-- relational integrity (workspace, parent, bindings, selections) is enforced
-- in the handler.

-- name: CreateAgentPreset :one
INSERT INTO agent_preset (workspace_id, name, description, parent_id, settings, created_by)
VALUES ($1, $2, $3, sqlc.narg('parent_id'), $4, sqlc.narg('created_by'))
RETURNING *;

-- name: GetAgentPresetInWorkspace :one
SELECT * FROM agent_preset
WHERE id = $1 AND workspace_id = $2;

-- name: GetAgentPresetByName :one
SELECT * FROM agent_preset
WHERE workspace_id = $1 AND lower(name) = lower(sqlc.arg('name')::text);

-- name: ListAgentPresets :many
SELECT * FROM agent_preset
WHERE workspace_id = $1
ORDER BY lower(name);

-- name: UpdateAgentPreset :one
UPDATE agent_preset SET
    name = $3,
    description = $4,
    parent_id = sqlc.narg('parent_id'),
    settings = $5,
    updated_at = now()
WHERE id = $1 AND workspace_id = $2
RETURNING *;

-- name: CountAgentPresetDependents :one
-- What still points at a preset: child presets, agent bindings, and issue or
-- chat selections. Deletion is refused while children or bindings exist;
-- selections are cleared with the preset.
SELECT
    (SELECT count(*) FROM agent_preset c WHERE c.workspace_id = $1 AND c.parent_id = $2)::bigint AS child_presets,
    (SELECT count(*) FROM agent_preset_binding b WHERE b.workspace_id = $1 AND b.preset_id = $2)::bigint AS bindings;

-- name: DeleteAgentPreset :exec
-- Removes the preset and any issue or chat selection of it, in one statement
-- scoped to the workspace.
WITH target AS (
    SELECT agent_preset.id FROM agent_preset WHERE agent_preset.id = $1 AND agent_preset.workspace_id = $2
),
cleared_issue_selections AS (
    DELETE FROM issue_run_preset WHERE workspace_id = $2 AND preset_id IN (SELECT target.id FROM target)
),
cleared_chat_selections AS (
    DELETE FROM chat_session_run_preset WHERE workspace_id = $2 AND preset_id IN (SELECT target.id FROM target)
)
DELETE FROM agent_preset WHERE agent_preset.id IN (SELECT target.id FROM target);

-- name: ListRuntimeIDsForAgentPreset :many
-- Runtimes of the agents whose runs a preset can shape: those bound to it, or
-- to a preset that extends it. Archived agents count, since restoring one
-- brings its presets back. UNION also ends the walk on a parent cycle.
WITH RECURSIVE reached AS (
    SELECT p.id FROM agent_preset p
    WHERE p.id = @preset_id AND p.workspace_id = @workspace_id
    UNION
    SELECT c.id FROM agent_preset c
    JOIN reached ON c.parent_id = reached.id
    WHERE c.workspace_id = @workspace_id
)
SELECT DISTINCT a.runtime_id::uuid AS runtime_id
FROM reached
JOIN agent_preset_binding b ON b.preset_id = reached.id AND b.workspace_id = @workspace_id
JOIN agent a ON a.id = b.agent_id
WHERE a.runtime_id IS NOT NULL;

-- name: ListAgentPresetBindings :many
SELECT * FROM agent_preset_binding
WHERE agent_id = $1
ORDER BY kind, created_at, preset_id;

-- name: DeleteAgentPresetBindings :exec
DELETE FROM agent_preset_binding WHERE agent_id = $1;

-- name: AddAgentPresetBinding :exec
INSERT INTO agent_preset_binding (agent_id, preset_id, kind, workspace_id)
VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: GetIssueRunPreset :one
SELECT * FROM issue_run_preset WHERE issue_id = $1;

-- name: SetIssueRunPreset :one
INSERT INTO issue_run_preset (issue_id, workspace_id, preset_id, set_by)
VALUES ($1, $2, $3, sqlc.narg('set_by'))
ON CONFLICT (issue_id) DO UPDATE SET
    preset_id = EXCLUDED.preset_id,
    set_by = EXCLUDED.set_by,
    updated_at = now()
RETURNING *;

-- name: ClearIssueRunPreset :exec
DELETE FROM issue_run_preset WHERE issue_id = $1 AND workspace_id = $2;

-- name: GetChatSessionRunPreset :one
SELECT * FROM chat_session_run_preset WHERE chat_session_id = $1;

-- name: SetChatSessionRunPreset :one
INSERT INTO chat_session_run_preset (chat_session_id, workspace_id, preset_id, set_by)
VALUES ($1, $2, $3, sqlc.narg('set_by'))
ON CONFLICT (chat_session_id) DO UPDATE SET
    preset_id = EXCLUDED.preset_id,
    set_by = EXCLUDED.set_by,
    updated_at = now()
RETURNING *;

-- name: ClearChatSessionRunPreset :exec
DELETE FROM chat_session_run_preset WHERE chat_session_id = $1 AND workspace_id = $2;
