-- name: InsertProjectFlowbackEvent :one
INSERT INTO project_flowback_event (
    workspace_id, project_id, issue_id, issue_identifier, issue_title,
    old_status, new_status, actor_type, actor_id, source_task_id, flowback_depth
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, sqlc.narg('actor_id'), sqlc.narg('source_task_id'), $9)
RETURNING *;

-- name: ListPendingProjectFlowbackEvents :many
SELECT * FROM project_flowback_event
WHERE project_id = $1 AND processed_at IS NULL
ORDER BY created_at ASC, id ASC
LIMIT $2;

-- name: MarkProjectFlowbackEventsProcessed :exec
UPDATE project_flowback_event
SET processed_at = now(),
    task_id = sqlc.narg('task_id')
WHERE id = ANY(@event_ids::uuid[])
  AND processed_at IS NULL;

-- name: CountRecentProjectFlowbackTasks :one
SELECT COUNT(DISTINCT task_id)::bigint
FROM project_flowback_event
WHERE project_id = $1
  AND processed_at >= $2
  AND task_id IS NOT NULL;

-- name: ListProjectsWithPendingFlowback :many
SELECT DISTINCT project_id
FROM project_flowback_event
WHERE processed_at IS NULL
ORDER BY project_id
LIMIT $1;
