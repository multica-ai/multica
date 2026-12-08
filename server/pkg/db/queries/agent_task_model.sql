-- name: CreateAgentTaskModel :exec
-- Runs in the transaction that inserts the task, so the claim never sees the
-- task without its model.
INSERT INTO agent_task_model (task_id, workspace_id, issue_id, model)
SELECT t.id, r.workspace_id, t.issue_id, sqlc.arg(model)::text
FROM agent_task_queue t
JOIN agent_runtime r ON r.id = t.runtime_id
WHERE t.id = sqlc.arg(task_id);

-- name: GetAgentTaskModel :one
SELECT model FROM agent_task_model WHERE task_id = $1;
