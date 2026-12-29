-- Project workflows (MUL-7420). A workflow selects and orders statuses from
-- the workspace's issue_status catalog. Projects opt in through
-- project.workflow_id; a project without one uses the workspace's Default
-- workflow row. Each step also stores who an issue entering it is handed to.

-- name: ListIssueWorkflows :many
SELECT * FROM issue_workflow
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
ORDER BY is_default DESC, lower(name), created_at, id;

-- name: GetDefaultIssueWorkflow :one
SELECT * FROM issue_workflow
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND is_default;

-- name: CreateDefaultIssueWorkflow :many
-- Returns no row when another request created the Default first.
INSERT INTO issue_workflow (workspace_id, name, description, initial_status_key, steps, is_default)
VALUES (
    sqlc.arg('workspace_id')::uuid,
    'Default',
    '',
    'todo',
    sqlc.arg('steps')::jsonb,
    true
)
ON CONFLICT (workspace_id) WHERE is_default DO NOTHING
RETURNING *;

-- name: ListNamedIssueWorkflowSteps :many
-- The steps of every workflow except Default, for the Default snapshot.
SELECT steps FROM issue_workflow
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND NOT is_default;

-- name: RemoveStatusFromDefaultIssueWorkflow :exec
-- An archived status leaves Default with it; Default never blocks an archive.
UPDATE issue_workflow SET
    steps = COALESCE((
        SELECT jsonb_agg(step ORDER BY ord)
        FROM jsonb_array_elements(steps) WITH ORDINALITY AS s(step, ord)
        WHERE step->>'status_key' <> sqlc.arg('status_key')::text
    ), '[]'::jsonb),
    updated_at = now()
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND is_default
  AND steps @> jsonb_build_array(jsonb_build_object('status_key', sqlc.arg('status_key')::text));

-- name: TransferSquadWorkflowStepsToLeader :execrows
-- Mirrors TransferSquadAssignees for workflow steps: an archived squad cannot
-- be assigned, so a step still handing off to it would refuse every issue
-- that enters it. The leader agent takes the step over.
UPDATE issue_workflow SET
    steps = (
        SELECT jsonb_agg(
            CASE WHEN step->'handler' @> jsonb_build_object('type', 'squad', 'id', sqlc.arg('squad_id')::text)
                THEN jsonb_set(step, '{handler}', jsonb_build_object('type', 'agent', 'id', sqlc.arg('leader_id')::text))
                ELSE step
            END ORDER BY ord)
        FROM jsonb_array_elements(steps) WITH ORDINALITY AS s(step, ord)
    ),
    updated_at = now()
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND steps @> jsonb_build_array(jsonb_build_object('handler', jsonb_build_object('type', 'squad', 'id', sqlc.arg('squad_id')::text)));

-- name: ListProjectsUsingDefaultIssueWorkflow :many
-- Projects whose default workflow is the Default row: no named workflow
-- alias and no binding list at all.
SELECT * FROM project
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND workflow_id IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM project_workflow pw WHERE pw.project_id = project.id
  )
ORDER BY created_at, id;

-- name: GetIssueWorkflow :one
SELECT * FROM issue_workflow
WHERE id = sqlc.arg('id')::uuid
  AND workspace_id = sqlc.arg('workspace_id')::uuid;

-- name: CreateIssueWorkflow :one
INSERT INTO issue_workflow (workspace_id, name, description, initial_status_key, steps, owner_id)
VALUES (
    sqlc.arg('workspace_id')::uuid,
    sqlc.arg('name')::text,
    sqlc.arg('description')::text,
    sqlc.arg('initial_status_key')::text,
    sqlc.arg('steps')::jsonb,
    sqlc.arg('owner_id')::uuid
)
RETURNING *;

-- name: UpdateIssueWorkflow :one
UPDATE issue_workflow SET
    name = sqlc.arg('name')::text,
    description = sqlc.arg('description')::text,
    initial_status_key = sqlc.arg('initial_status_key')::text,
    steps = sqlc.arg('steps')::jsonb,
    updated_at = now()
WHERE id = sqlc.arg('id')::uuid
  AND workspace_id = sqlc.arg('workspace_id')::uuid
RETURNING *;

-- name: DeleteIssueWorkflow :execrows
DELETE FROM issue_workflow
WHERE id = sqlc.arg('id')::uuid
  AND workspace_id = sqlc.arg('workspace_id')::uuid
  AND NOT is_default;

-- name: DeleteIssueWorkflowsForWorkspace :exec
-- No foreign keys by project rule, so workspace teardown cleans up here.
DELETE FROM issue_workflow WHERE workspace_id = sqlc.arg('workspace_id')::uuid;

-- name: ListIssueWorkflowNamesUsingStatusKey :many
-- Archive guard for the status catalog: a status a workflow still lists cannot
-- be retired, or that workflow's projects would lose a column.
SELECT name FROM issue_workflow
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND NOT is_default
  AND steps @> jsonb_build_array(jsonb_build_object('status_key', sqlc.arg('status_key')::text))
ORDER BY lower(name);

-- name: ListProjectsUsingIssueWorkflow :many
-- Projects that use the workflow: the legacy single-workflow alias, or any
-- binding entry. A project's list is ordered, so "using" never means
-- "defaulting to".
SELECT * FROM project
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND (
    workflow_id = sqlc.arg('workflow_id')::uuid
    OR EXISTS (
      SELECT 1 FROM project_workflow pw
      WHERE pw.project_id = project.id
        AND pw.workflow_id = sqlc.arg('workflow_id')::uuid
    )
  )
ORDER BY created_at, id;

-- name: CountProjectIssuesByStatus :many
-- Status census of the issues that BELONG to workflow member_workflow_id in
-- the given projects: issues created inside it, plus the legacy NULL rows
-- whose project's default binding resolves to it. A default_workflow_id of
-- NULL (the workspace has not stored its Default row yet) falls back to a
-- sentinel no workflow matches, so unbound NULL issues are excluded rather
-- than attributed to a workflow that has no row. Used to plan a workflow
-- edit that removes statuses.
SELECT status, COUNT(*)::bigint AS issue_count
FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND project_id = ANY(sqlc.arg('project_ids')::uuid[])
  AND (
    workflow_id = sqlc.arg('member_workflow_id')::uuid
    OR (
      workflow_id IS NULL
      AND COALESCE(
        (
          SELECT pw.workflow_id FROM project_workflow pw
          WHERE pw.project_id = issue.project_id
          ORDER BY pw.position, pw.workflow_id
          LIMIT 1
        ),
        (SELECT p.workflow_id FROM project p WHERE p.id = issue.project_id),
        COALESCE(sqlc.narg('default_workflow_id')::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
      ) = sqlc.arg('member_workflow_id')::uuid
    )
  )
GROUP BY status
ORDER BY status;

-- name: CountProjectDefaultIssuesByStatus :many
-- Status census of the project's NULL-workflow issues: the ones that follow
-- the project's default workflow at read time. Used to plan the legacy
-- workflow-switch alias, which moves only issues that follow the default and
-- leaves every issue bound to another workflow alone.
SELECT status, COUNT(*)::bigint AS issue_count
FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND project_id = ANY(sqlc.arg('project_ids')::uuid[])
  AND workflow_id IS NULL
GROUP BY status
ORDER BY status;

-- name: RemapProjectIssueStatus :many
-- Moves issues that BELONG to workflow member_workflow_id of the given
-- projects from one status to another as part of an administrative workflow
-- change. Mirrors UpdateIssueStatus: the issue is re-ranked to the top of its
-- new column, the revision advances, and a duplicate mark only survives
-- cancelled -> cancelled (never the case here, because from and to differ).
-- It deliberately touches nothing else, so it never hands an issue off or
-- starts a run. The membership predicate mirrors CountProjectIssuesByStatus.
UPDATE issue AS i SET
    status = sqlc.arg('to_status')::text,
    duplicate_of_issue_id = NULL,
    position = (
        SELECT COALESCE(MIN(target.position), 0) - 1
        FROM issue AS target
        WHERE target.workspace_id = i.workspace_id
          AND target.status = sqlc.arg('to_status')::text
    ),
    revision = i.revision + 1,
    last_activity_at = GREATEST(COALESCE(i.last_activity_at, i.updated_at), now()),
    updated_at = now()
WHERE i.workspace_id = sqlc.arg('workspace_id')::uuid
  AND i.project_id = ANY(sqlc.arg('project_ids')::uuid[])
  AND i.status = sqlc.arg('from_status')::text
  AND i.status <> sqlc.arg('to_status')::text
  AND (
    i.workflow_id = sqlc.arg('member_workflow_id')::uuid
    OR (
      i.workflow_id IS NULL
      AND COALESCE(
        (
          SELECT pw.workflow_id FROM project_workflow pw
          WHERE pw.project_id = i.project_id
          ORDER BY pw.position, pw.workflow_id
          LIMIT 1
        ),
        (SELECT p.workflow_id FROM project p WHERE p.id = i.project_id),
        COALESCE(sqlc.narg('default_workflow_id')::uuid, '00000000-0000-0000-0000-000000000000'::uuid)
      ) = sqlc.arg('member_workflow_id')::uuid
    )
  )
RETURNING i.*;

-- name: RemapProjectDefaultIssueStatus :many
-- Moves the project's NULL-workflow issues — the ones that follow its
-- default workflow — from one status to another, as the legacy workflow
-- switch alias does. Issues bound to another workflow keep theirs.
UPDATE issue AS i SET
    status = sqlc.arg('to_status')::text,
    duplicate_of_issue_id = NULL,
    position = (
        SELECT COALESCE(MIN(target.position), 0) - 1
        FROM issue AS target
        WHERE target.workspace_id = i.workspace_id
          AND target.status = sqlc.arg('to_status')::text
    ),
    revision = i.revision + 1,
    last_activity_at = GREATEST(COALESCE(i.last_activity_at, i.updated_at), now()),
    updated_at = now()
WHERE i.workspace_id = sqlc.arg('workspace_id')::uuid
  AND i.project_id = ANY(sqlc.arg('project_ids')::uuid[])
  AND i.status = sqlc.arg('from_status')::text
  AND i.status <> sqlc.arg('to_status')::text
  AND i.workflow_id IS NULL
RETURNING i.*;

-- name: CountIssuesOnWorkflow :one
-- Issues across the workspace that BELONG to the workflow (created inside
-- it). Deleting a workflow also refuses while any of these remain, even
-- where no project lists it as a binding anymore.
SELECT COUNT(*)::bigint FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND workflow_id = sqlc.arg('workflow_id')::uuid;

-- name: LockProjectForWorkflowChange :one
-- Serializes concurrent workflow switches of one project.
SELECT * FROM project
WHERE id = sqlc.arg('id')::uuid
  AND workspace_id = sqlc.arg('workspace_id')::uuid
FOR UPDATE;

-- name: SetProjectWorkflow :one
UPDATE project SET
    workflow_id = sqlc.narg('workflow_id')::uuid,
    updated_at = now()
WHERE id = sqlc.arg('id')::uuid
  AND workspace_id = sqlc.arg('workspace_id')::uuid
RETURNING *;
