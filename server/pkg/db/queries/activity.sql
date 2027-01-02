-- name: ListActivitiesForIssue :many
-- The NEWEST $2 activities for an issue, returned in chronological order.
--
-- The cap has to bite at the OLD end, not the new one. The inner query takes
-- the window with the keyset ordering (created_at DESC, id DESC), which
-- idx_activity_log_issue_keyset (migration 068) satisfies without a sort step —
-- it is not an index-only scan, since the index does not cover the columns
-- SELECT * needs, so the heap is still read for the rows in the window. The
-- outer query re-sorts ascending so every caller keeps the chronological
-- contract it already had.
--
-- Capping with ORDER BY created_at ASC instead discards the newest rows, which
-- made a busy issue's timeline appear to stop at some point in the past with no
-- indication anything was missing. Activity is machine-paced (description
-- autosave, every agent run, status/assignee changes), so this was reachable in
-- normal use, not only on pathological issues (MUL-5492).
-- Legacy task_completed / task_failed rows are excluded at read time so
-- historical rows no longer consume the 2000-row cap or render redundant
-- empty-detail lines alongside first-class run blocks (MUL-11181).
SELECT * FROM (
    SELECT * FROM activity_log
    WHERE issue_id = $1
      AND action NOT IN ('task_completed', 'task_failed')
    ORDER BY created_at DESC, id DESC
    LIMIT $2
) AS recent
ORDER BY created_at ASC, id ASC;

-- name: CreateActivity :one
-- Takes the workspace write fence (see LockWorkspaceForDelete), then the
-- FOR KEY SHARE lock on the issue row that the activity_log.issue_id foreign
-- key used to take (MUL-11573), in the order lock_task_owner_rows takes them.
-- The issue lock conflicts with the FOR UPDATE an issue delete holds while it
-- clears the issue's rows, so an entry written against an issue that is being
-- deleted waits, finds the issue gone and writes nothing (pgx.ErrNoRows).
INSERT INTO activity_log (
    workspace_id, issue_id, actor_type, actor_id, action, details, id
)
SELECT $1, $2, $3, $4, $5, $6, COALESCE(sqlc.narg('id')::uuid, gen_random_uuid())
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
  AND ($2::uuid IS NULL
       OR EXISTS (SELECT 1 FROM issue WHERE issue.id = $2 FOR KEY SHARE))
RETURNING *;

-- name: HasSquadLeaderNoActionEvaluationForTask :one
SELECT EXISTS (
  SELECT 1
  FROM activity_log
  WHERE issue_id = @issue_id
    AND actor_type = 'agent'
    AND actor_id = @agent_id
    AND action = 'squad_leader_evaluated'
    AND details->>'outcome' = 'no_action'
    AND details->>'task_id' = @task_id::text
) AS exists;

-- name: GetLastIssueStatusChange :one
-- Who last changed an issue's status, and to what: names the mover when an
-- agent's status change is refused because the issue left its step (MUL-7420).
SELECT actor_type, actor_id FROM activity_log
WHERE issue_id = @issue_id AND action = 'status_changed'
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: ListRecentSquadHandoffs :many
-- The newest squad handoff records on one issue, newest first. Served by
-- idx_activity_log_issue_keyset; the action filter is applied to that window.
SELECT * FROM activity_log
WHERE issue_id = @issue_id
  AND action = 'squad_handoff'
ORDER BY created_at DESC, id DESC
LIMIT @row_limit;

-- name: CountSquadMemberHandoffsSince :one
-- exclude_comment_id leaves out a replayed comment's own records.
SELECT count(*) FROM activity_log
WHERE issue_id = @issue_id
  AND action = 'squad_handoff'
  AND details->>'kind' = 'member'
  AND created_at > @since
  AND details->>'comment_id' IS DISTINCT FROM sqlc.narg(exclude_comment_id)::text;

-- name: ListChildActivity :many
-- Keep the parent timeline's window independent. Bound both the sibling
-- fan-out and each source before merging. Creation and run milestones have
-- canonical timestamps; never replay their legacy activity_log copies.
WITH children AS MATERIALIZED (
    SELECT i.id, i.creator_type, i.creator_id, i.created_at
    FROM issue i
    WHERE i.workspace_id = @workspace_id AND i.parent_issue_id = @parent_issue_id
      AND i.id <> @parent_issue_id
      AND (i.project_id IS NULL OR EXISTS (
          SELECT 1 FROM project p
          WHERE p.id = i.project_id AND p.workspace_id = i.workspace_id
            AND p.archived_at IS NULL
            AND (sqlc.narg(hidden_project_ids)::uuid[] IS NULL
                 OR NOT (p.id = ANY(sqlc.narg(hidden_project_ids)::uuid[])))
      ))
    ORDER BY COALESCE(i.last_activity_at, i.created_at) DESC, i.id DESC
    LIMIT @child_limit
), milestones AS (
    SELECT c.id AS issue_id, c.id AS source_id, c.creator_type AS actor_type,
           c.creator_id AS actor_id, 'created'::text AS action,
           '{}'::jsonb AS details, c.created_at
    FROM children c
    UNION ALL
    SELECT c.id, a.id, a.actor_type, a.actor_id, a.action,
           jsonb_strip_nulls(jsonb_build_object(
               'from', a.details->>'from', 'to', a.details->>'to',
               'from_id', a.details->>'from_id', 'to_id', a.details->>'to_id',
               'to_type', a.details->>'to_type', 'kind', a.details->>'kind',
               'from_agent_id', a.details->>'from_agent_id',
               'to_agent_id', a.details->>'to_agent_id',
               'handoff_to_type', a.details->>'handoff_to_type',
               'handoff_to_id', a.details->>'handoff_to_id'
           )), a.created_at
    FROM children c
    CROSS JOIN LATERAL (
        SELECT l.id, l.actor_id, COALESCE(l.actor_type, '') AS actor_type, l.action, l.details, l.created_at
        FROM activity_log l
        WHERE l.workspace_id = @workspace_id AND l.issue_id = c.id
          AND l.action IN ('status_changed', 'assignee_changed', 'squad_handoff', 'task_reassigned')
        ORDER BY l.created_at DESC, l.id DESC
        LIMIT @event_limit
    ) a
    UNION ALL
    SELECT c.id, t.id, 'agent', t.agent_id, e.action, '{}'::jsonb, e.at
    FROM children c
    CROSS JOIN LATERAL (
        SELECT q.id, q.agent_id, q.started_at, q.completed_at, q.status
        FROM agent_task_queue q
        WHERE q.issue_id = c.id
          AND (q.started_at IS NOT NULL OR q.completed_at IS NOT NULL)
        ORDER BY GREATEST(q.started_at, q.completed_at) DESC, q.id DESC
        LIMIT @event_limit
    ) t
    JOIN agent ag ON ag.id = t.agent_id AND ag.workspace_id = @workspace_id
    CROSS JOIN LATERAL (VALUES
        ('task_started', t.started_at),
        ('task_' || t.status, CASE WHEN t.status IN ('completed', 'failed', 'cancelled') THEN t.completed_at END)
    ) e(action, at)
    WHERE e.at IS NOT NULL
)
SELECT issue_id, source_id, actor_type, actor_id, action, details, created_at
FROM milestones
ORDER BY created_at DESC, source_id DESC, action ASC
LIMIT @event_limit;
