-- name: ListLabels :many
SELECT l.*,
    CASE l.resource_type
        -- MUL-8472: issues in private projects the caller cannot see are not counted.
        WHEN 'issue' THEN (SELECT COUNT(*) FROM issue_to_label x WHERE x.label_id = l.id
            AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT EXISTS (
                SELECT 1 FROM issue hidden_issue
                WHERE hidden_issue.id = x.issue_id
                  AND COALESCE(hidden_issue.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])
            )))
        WHEN 'agent' THEN (SELECT COUNT(*) FROM agent_to_label x WHERE x.label_id = l.id)
        WHEN 'skill' THEN (SELECT COUNT(*) FROM skill_to_label x WHERE x.label_id = l.id)
        ELSE 0
    END::bigint AS usage_count
FROM issue_label l
WHERE l.workspace_id = sqlc.arg('workspace_id')::uuid
  AND l.resource_type = sqlc.arg('resource_type')::text
ORDER BY LOWER(name) ASC;

-- name: GetLabel :one
SELECT * FROM issue_label
WHERE id = $1 AND workspace_id = $2;

-- name: CreateLabel :one
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO issue_label (workspace_id, resource_type, name, description, color)
SELECT $1, $2, $3, $4, $5
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
RETURNING *;

-- name: UpdateLabel :one
UPDATE issue_label SET
    name = COALESCE(sqlc.narg('name'), name),
    description = COALESCE(sqlc.narg('description'), description),
    color = COALESCE(sqlc.narg('color'), color),
    updated_at = now()
WHERE id = $1 AND workspace_id = $2
RETURNING *;

-- name: DeleteLabel :one
-- :one RETURNING id so the handler distinguishes pgx.ErrNoRows (→ 404) from
-- infrastructure errors (→ 500), and avoids a TOCTOU precheck.
--
-- Run it before the Delete*LabelAssignmentsByLabel cleanups below, in the same
-- transaction. Every attach takes FOR KEY SHARE on the label, so once this
-- statement holds the row no new assignment can name it, and one that locked
-- it earlier has committed before the cleanups read.
DELETE FROM issue_label
WHERE id = $1 AND workspace_id = $2
RETURNING id;

-- The resource-label junctions deliberately have no foreign keys. Keeping
-- their cleanup in the same application transaction as the owner deletion
-- avoids database-level cascades with unreviewed locking and audit behavior.

-- name: DeleteIssueLabelAssignmentsByLabel :exec
DELETE FROM issue_to_label WHERE label_id = $1;

-- name: DeleteAgentLabelAssignmentsByLabel :exec
DELETE FROM agent_to_label WHERE label_id = $1;

-- name: DeleteSkillLabelAssignmentsByLabel :exec
DELETE FROM skill_to_label WHERE label_id = $1;

-- name: DeleteBuilderAgentLabelAssignments :exec
-- The labels of a builder session's hidden carrier agent, deleted with it.
-- Same guard as LockAgentBuilderCarrierForDelete, so a chat with a shared agent never
-- strips that agent's labels.
DELETE FROM agent_to_label
WHERE agent_id = (
    SELECT a.id FROM agent AS a
    WHERE a.id = $1 AND a.kind = 'system' AND a.system_key LIKE 'agent_builder:%'
);

-- name: DeleteSkillLabelAssignmentsBySkill :exec
DELETE FROM skill_to_label WHERE skill_id = $1;

-- The single-entity cleanups above cover one agent/skill at a time. The runtime
-- variant below covers runtime and runtime-profile bulk hard deletes, where the
-- owning agents disappear without passing through a per-entity delete.
-- Workspace-wide cleanup lives in DeleteWorkspace so it is atomic with that
-- workspace's existing multi-table teardown.

-- name: DeleteAgentLabelAssignmentsBySystemRuntimeAgents :exec
-- Runtime teardown hard-deletes the system agents bound to the runtime (user
-- agents are unbound and kept since MUL-5559). Clear only those agents' label
-- links so none survive the agent hard-delete — a surviving unbound agent must
-- keep its labels.
DELETE FROM agent_to_label
WHERE agent_id IN (SELECT id FROM agent WHERE runtime_id = $1 AND kind = 'system');

-- name: AttachLabelToIssueOnCreate :exec
-- Workspace-guarded INSERT: the WHERE EXISTS clauses ensure both the issue
-- and the label belong to the given workspace. A future caller that forgets
-- handler-level prechecks still cannot attach labels across workspaces. The
-- label is locked FOR KEY SHARE, as by its dropped foreign key, to fence the
-- write against DeleteLabel; the issue is the create transaction's own new row.
WITH touched_issue AS (
    UPDATE issue
    SET last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
    WHERE issue.id = sqlc.arg('issue_id')::uuid
      AND issue.workspace_id = sqlc.arg('workspace_id')::uuid
      AND NOT EXISTS (
          SELECT 1 FROM issue_to_label
          WHERE issue_to_label.issue_id = sqlc.arg('issue_id')::uuid
            AND issue_to_label.label_id = sqlc.arg('label_id')::uuid
      )
      AND EXISTS (
          SELECT 1 FROM issue_label
          WHERE issue_label.id = sqlc.arg('label_id')::uuid
            AND issue_label.workspace_id = sqlc.arg('workspace_id')::uuid
            AND issue_label.resource_type = 'issue'
          FOR KEY SHARE
      )
    RETURNING issue.id
)
INSERT INTO issue_to_label (issue_id, label_id)
SELECT sqlc.arg('issue_id')::uuid, sqlc.arg('label_id')::uuid
WHERE EXISTS (SELECT 1 FROM touched_issue)
ON CONFLICT DO NOTHING;

-- name: AttachLabelToIssue :one
-- Locks the issue and then the label FOR KEY SHARE: the locks the dropped
-- issue_id and label_id foreign keys took, in the order they took them. The issue lock
-- fences the write against an issue delete (MUL-11573): a label attached while
-- the issue is being deleted waits for the delete and then attaches nothing.
-- The label lock fences it against DeleteLabel. The order matters to workspace
-- teardown, which holds every issue FOR UPDATE before it deletes the labels:
-- an attach waiting on its issue holds nothing teardown needs, while one
-- holding its label would deadlock with it. target_label cannot lock its row
-- before target_issue has returned.
WITH target_issue AS (
    SELECT i.id FROM issue i
    WHERE i.id = sqlc.arg('issue_id')::uuid
      AND i.workspace_id = sqlc.arg('workspace_id')::uuid
    FOR KEY SHARE
), target_label AS (
    SELECT l.id FROM issue_label l
    WHERE l.id = sqlc.arg('label_id')::uuid
      AND l.workspace_id = sqlc.arg('workspace_id')::uuid
      AND l.resource_type = 'issue'
      AND EXISTS (SELECT 1 FROM target_issue)
    FOR KEY SHARE
), inserted AS (
    INSERT INTO issue_to_label (issue_id, label_id)
    SELECT sqlc.arg('issue_id')::uuid, target_label.id FROM target_label
    ON CONFLICT DO NOTHING
    RETURNING issue_id
), bumped AS (
    UPDATE issue
    SET revision = revision + 1,
        last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
    WHERE id IN (SELECT issue_id FROM inserted)
    RETURNING revision
)
SELECT EXISTS(SELECT 1 FROM inserted) AS changed,
       COALESCE((SELECT revision FROM bumped), 0)::bigint AS issue_revision;

-- name: DetachLabelFromIssue :one
-- Workspace-guarded DELETE: only deletes if the issue is in the given
-- workspace. Mirror of the attach query.
WITH deleted AS (
    DELETE FROM issue_to_label
    WHERE issue_id = sqlc.arg('issue_id')::uuid
      AND label_id = sqlc.arg('label_id')::uuid
      AND EXISTS (
          SELECT 1 FROM issue i
          WHERE i.id = sqlc.arg('issue_id')::uuid
            AND i.workspace_id = sqlc.arg('workspace_id')::uuid
      )
    RETURNING issue_id
), bumped AS (
    UPDATE issue
    SET revision = revision + 1,
        last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
    WHERE id IN (SELECT issue_id FROM deleted)
    RETURNING revision
)
SELECT EXISTS(SELECT 1 FROM deleted) AS changed,
       COALESCE((SELECT revision FROM bumped), 0)::bigint AS issue_revision;

-- name: ListLabelsByIssue :many
-- Workspace filter at the SQL layer (mirrors GetProjectInWorkspace). Any caller
-- that passes the wrong workspace gets an empty list rather than leaking labels.
SELECT l.*
FROM issue_label l
JOIN issue_to_label il ON il.label_id = l.id
WHERE il.issue_id = sqlc.arg('issue_id')::uuid
  AND l.workspace_id = sqlc.arg('workspace_id')::uuid
  AND l.resource_type = 'issue'
ORDER BY LOWER(l.name) ASC;

-- name: ListLabelsForIssues :many
-- Bulk variant: fetch labels for many issues in one round-trip so the issue
-- list endpoints can fold labels into each row without N+1 queries from the
-- client. Workspace-guarded the same way as ListLabelsByIssue.
SELECT il.issue_id, l.*
FROM issue_label l
JOIN issue_to_label il ON il.label_id = l.id
WHERE il.issue_id = ANY(sqlc.arg('issue_ids')::uuid[])
  AND l.workspace_id = sqlc.arg('workspace_id')::uuid
  AND l.resource_type = 'issue'
ORDER BY il.issue_id, LOWER(l.name) ASC;

-- name: ListLabelsByAgent :many
SELECT l.*
FROM issue_label l
JOIN agent_to_label atl ON atl.label_id = l.id
WHERE atl.agent_id = sqlc.arg('agent_id')::uuid
  AND l.workspace_id = sqlc.arg('workspace_id')::uuid
  AND l.resource_type = 'agent'
ORDER BY LOWER(l.name) ASC;

-- name: AttachLabelToAgent :exec
INSERT INTO agent_to_label (agent_id, label_id)
SELECT sqlc.arg('agent_id')::uuid, sqlc.arg('label_id')::uuid
WHERE EXISTS (
    SELECT 1 FROM agent a
    WHERE a.id = sqlc.arg('agent_id')::uuid
      AND a.workspace_id = sqlc.arg('workspace_id')::uuid
)
AND EXISTS (
    SELECT 1 FROM issue_label l
    WHERE l.id = sqlc.arg('label_id')::uuid
      AND l.workspace_id = sqlc.arg('workspace_id')::uuid
      AND l.resource_type = 'agent'
    FOR KEY SHARE
)
ON CONFLICT DO NOTHING;

-- name: DetachLabelFromAgent :exec
DELETE FROM agent_to_label
WHERE agent_id = sqlc.arg('agent_id')::uuid
  AND label_id = sqlc.arg('label_id')::uuid
  AND EXISTS (
      SELECT 1 FROM agent a
      WHERE a.id = sqlc.arg('agent_id')::uuid
        AND a.workspace_id = sqlc.arg('workspace_id')::uuid
  );

-- name: ListLabelsBySkill :many
SELECT l.*
FROM issue_label l
JOIN skill_to_label stl ON stl.label_id = l.id
WHERE stl.skill_id = sqlc.arg('skill_id')::uuid
  AND l.workspace_id = sqlc.arg('workspace_id')::uuid
  AND l.resource_type = 'skill'
ORDER BY LOWER(l.name) ASC;

-- name: ListLabelsForSkills :many
SELECT stl.skill_id, l.*
FROM issue_label l
JOIN skill_to_label stl ON stl.label_id = l.id
WHERE stl.skill_id = ANY(sqlc.arg('skill_ids')::uuid[])
  AND l.workspace_id = sqlc.arg('workspace_id')::uuid
  AND l.resource_type = 'skill'
ORDER BY stl.skill_id, LOWER(l.name) ASC;

-- name: AttachLabelToSkill :exec
INSERT INTO skill_to_label (skill_id, label_id)
SELECT sqlc.arg('skill_id')::uuid, sqlc.arg('label_id')::uuid
WHERE EXISTS (
    SELECT 1 FROM skill s
    WHERE s.id = sqlc.arg('skill_id')::uuid
      AND s.workspace_id = sqlc.arg('workspace_id')::uuid
)
AND EXISTS (
    SELECT 1 FROM issue_label l
    WHERE l.id = sqlc.arg('label_id')::uuid
      AND l.workspace_id = sqlc.arg('workspace_id')::uuid
      AND l.resource_type = 'skill'
    FOR KEY SHARE
)
ON CONFLICT DO NOTHING;

-- name: DetachLabelFromSkill :exec
DELETE FROM skill_to_label
WHERE skill_id = sqlc.arg('skill_id')::uuid
  AND label_id = sqlc.arg('label_id')::uuid
  AND EXISTS (
      SELECT 1 FROM skill s
      WHERE s.id = sqlc.arg('skill_id')::uuid
        AND s.workspace_id = sqlc.arg('workspace_id')::uuid
  );

-- name: LockWorkspaceForLabelWrite :one
-- Activity rows take this fence too. Acquire it before locking the issue.
SELECT id FROM workspace WHERE id = $1 FOR KEY SHARE;

-- name: LockIssueLabels :many
-- Run after LockIssueForWrite (or inserting the issue), in a new statement
-- snapshot. SHARE protects names as well as existence until commit. Lock both
-- the requested and existing labels so a rename cannot race a replacement.
SELECT l.* FROM issue_label l
WHERE l.workspace_id = sqlc.arg(workspace_id)::uuid AND l.resource_type = 'issue'
  AND (l.id = ANY(sqlc.arg(label_ids)::uuid[]) OR l.id IN (
    SELECT il.label_id FROM issue_to_label il WHERE il.issue_id = sqlc.arg(issue_id)::uuid
  ))
ORDER BY l.id FOR SHARE;

-- name: LockLabelRename :exec
-- Serialize two different labels moving into the same key. Assignment
-- writers instead synchronize with the UPDATE via LockIssueLabels.
SELECT pg_advisory_xact_lock(hashtextextended('label-rename:' || sqlc.arg(workspace_id)::uuid::text, 0));

-- name: ListCoassignedIssueLabelNames :many
SELECT DISTINCT l.name FROM issue_to_label a
JOIN issue i ON i.id = a.issue_id AND i.workspace_id = sqlc.arg(workspace_id)::uuid
JOIN issue_to_label b ON b.issue_id = i.id AND b.label_id <> a.label_id
JOIN issue_label l ON l.id = b.label_id AND l.workspace_id = i.workspace_id AND l.resource_type = 'issue'
WHERE a.label_id = sqlc.arg(label_id)::uuid;
