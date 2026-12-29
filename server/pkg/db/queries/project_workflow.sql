-- Project workflow bindings (MUL-12100). A project binds an ordered list of
-- workflows; the first entry is the project's default workflow and
-- project.workflow_id stays its alias. No foreign keys by project rule: the
-- handlers validate workspace membership inside the project's locked
-- transaction, and workspace teardown deletes rows here.

-- name: ListProjectWorkflowBindings :many
SELECT * FROM project_workflow
WHERE project_id = sqlc.arg('project_id')::uuid
  AND workspace_id = sqlc.arg('workspace_id')::uuid
ORDER BY position, workflow_id;

-- name: ListWorkspaceProjectWorkflowBindings :many
-- Every binding of the workspace, for responses that map workflows to the
-- projects using them in one round trip.
SELECT * FROM project_workflow
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
ORDER BY project_id, position, workflow_id;

-- name: AddProjectWorkflowBinding :exec
INSERT INTO project_workflow (workspace_id, project_id, workflow_id, position)
VALUES (
    sqlc.arg('workspace_id')::uuid,
    sqlc.arg('project_id')::uuid,
    sqlc.arg('workflow_id')::uuid,
    sqlc.arg('position')::int
)
ON CONFLICT (project_id, workflow_id) DO NOTHING;

-- name: DeleteProjectWorkflowBindings :exec
-- Replaces the whole list inside the caller's transaction; the handlers
-- re-insert the survivors with fresh positions.
DELETE FROM project_workflow
WHERE project_id = sqlc.arg('project_id')::uuid
  AND workspace_id = sqlc.arg('workspace_id')::uuid;

-- name: DeleteProjectWorkflowsForWorkspace :exec
-- No foreign keys by project rule, so workspace teardown cleans up here.
DELETE FROM project_workflow WHERE workspace_id = sqlc.arg('workspace_id')::uuid;

-- name: GetProjectWorkflowBinding :one
SELECT * FROM project_workflow
WHERE project_id = sqlc.arg('project_id')::uuid
  AND workflow_id = sqlc.arg('workflow_id')::uuid
  AND workspace_id = sqlc.arg('workspace_id')::uuid;

-- name: CountProjectIssuesByWorkflowMembership :many
-- Per-workflow issue census of one project: explicit members (an issue
-- created inside the workflow) and the legacy NULL bucket (issues that
-- belong to the project's default workflow, resolved at read time). Binding
-- writes use it to refuse removing a workflow that still holds issues.
SELECT workflow_id, COUNT(*)::bigint AS issue_count
FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND project_id = sqlc.arg('project_id')::uuid
GROUP BY workflow_id;

-- name: MaterializeProjectDefaultIssues :execrows
-- Stamps the project's NULL-workflow issues with the workflow they already
-- belong to, so a binding write that moves the default role to another entry
-- cannot silently rebind them (tasks never change workflow). Returns the
-- number of rows it stamped.
UPDATE issue
SET workflow_id = sqlc.arg('workflow_id')::uuid
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND project_id = sqlc.arg('project_id')::uuid
  AND workflow_id IS NULL
RETURNING *;

-- name: SetProjectDefaultWorkflowAlias :exec
-- project.workflow_id stays the alias of the binding list's first entry;
-- NULL keeps meaning the workspace Default workflow.
UPDATE project SET
    workflow_id = sqlc.narg('workflow_id')::uuid,
    updated_at = now()
WHERE id = sqlc.arg('id')::uuid
  AND workspace_id = sqlc.arg('workspace_id')::uuid;
