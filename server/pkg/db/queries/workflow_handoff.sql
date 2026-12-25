-- name: LockWorkflowSquadHandoff :one
-- Serialize admission for one issue without taking its owner-row locks out of
-- the order lock_task_owner_rows uses to fence workspace teardown.
-- Returns the database clock: the handoff row's fire_at must be due by the same
-- clock the promoter compares it against (fire_at <= now()).
SELECT now()::timestamptz AS locked_at
FROM (SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg('issue_id')::uuid::text || ':workflow_squad_handoff', 0))) AS handoff_lock;

-- name: GetWorkflowSquadHandoffTask :one
-- A replay of the same status write is already covered, including after claim
-- or completion. A later visit to the same stage has a different issue revision.
SELECT id FROM agent_task_queue
WHERE issue_id = @issue_id
  AND agent_id = @agent_id
  AND squad_id = @squad_id
  AND is_leader_task
  AND context->>'workflow_handoff_revision' = sqlc.arg('issue_revision')::bigint::text
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: ListAssigneeRunsForHandoff :many
-- Preview and explicit stop must cover every unfinished run of the previous
-- assignee, including stage handoffs still waiting for a pending queue slot.
SELECT id, agent_id, status, started_at, created_at
FROM agent_task_queue
WHERE issue_id = @issue_id
  AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
  AND (
    (sqlc.arg('assignee_type')::text = 'agent' AND agent_id = @assignee_id)
    OR (sqlc.arg('assignee_type')::text = 'squad' AND (squad_id = @assignee_id OR context->>'squad_first_executor_squad_id' = sqlc.arg('assignee_id')::uuid::text))
  )
ORDER BY created_at DESC, id DESC;

-- An agent's "assignment lane" on an issue is the work it holds as the issue's
-- assignee: rows outside every comment thread that answer no comment, belong to
-- no wakeup and were not made for a squad. Comment runs answer a person, and
-- wakeups and squad stages carry their own binding, so the queries below leave
-- them alone. Only rows no
-- daemon has claimed yet (queued, or deferred waiting for the slot) change:
-- a claimed run already holds its brief and is never interrupted here
-- (MUL-4113, MUL-10597, MUL-10519).

-- name: CancelUnclaimedAssignmentTasks :many
-- The issue left the state these runs were queued for.
UPDATE agent_task_queue
SET status = 'cancelled', completed_at = now(), prepare_lease_expires_at = NULL,
    cancelled_by_type = sqlc.arg('cancelled_by_type'),
    cancelled_by_id = sqlc.narg('cancelled_by_id'),
    cancelled_by_name = sqlc.narg('cancelled_by_name')
WHERE issue_id = @issue_id
  AND agent_id = @agent_id
  AND status IN ('queued', 'deferred')
  AND comment_thread_id IS NULL
  AND trigger_comment_id IS NULL
  AND cardinality(coalesced_comment_ids) = 0
  AND context->>'wakeup_id' IS NULL
  AND squad_id IS NULL
  AND COALESCE(context->>'channel_issue_media_pending', '') <> 'true'
RETURNING *;

-- name: CancelUnclaimedSquadAssignmentTasks :many
-- The issue left this squad before its initial assignment run (leader or
-- direct first-executor) was claimed. Comment handoffs, wakeups, workflow
-- stage handoffs, and claimed/running work are untouched.
UPDATE agent_task_queue
SET status = 'cancelled', completed_at = now(), prepare_lease_expires_at = NULL,
    cancelled_by_type = sqlc.arg('cancelled_by_type'),
    cancelled_by_id = sqlc.narg('cancelled_by_id'),
    cancelled_by_name = sqlc.narg('cancelled_by_name')
WHERE issue_id = @issue_id
  AND (
    squad_id = @squad_id
    OR context->>'squad_first_executor_squad_id' = sqlc.arg('squad_id')::uuid::text
  )
  AND status IN ('queued', 'deferred')
  AND comment_thread_id IS NULL
  AND trigger_comment_id IS NULL
  AND cardinality(coalesced_comment_ids) = 0
  AND context->>'wakeup_id' IS NULL
  AND COALESCE(context->>'workflow_handoff_revision', '') = ''
  AND COALESCE(trigger_evidence_kind, '') <> 'delegated_failure'
  AND COALESCE(context->>'channel_issue_media_pending', '') <> 'true'
RETURNING *;

-- name: RebindUnclaimedAssignmentTasks :many
-- Moves the runs to the step the issue is on now, so each acts where the issue
-- stands when it starts. A workflow handoff also stamps its issue revision,
-- which marks the write as covered if it is replayed. Nothing moves unless the
-- issue still sits at that step with this agent: a write that a newer one
-- overtook must not pull the runs back to the step the issue left.
UPDATE agent_task_queue
SET workflow_step = @workflow_step,
    context = CASE
        WHEN sqlc.narg('workflow_handoff_revision')::bigint IS NULL THEN context
        ELSE COALESCE(context, '{}'::jsonb) || jsonb_build_object(
            'workflow_handoff_revision', sqlc.narg('workflow_handoff_revision')::bigint
        )
    END
WHERE issue_id = @issue_id
  AND agent_id = @agent_id
  AND status IN ('queued', 'deferred')
  AND comment_thread_id IS NULL
  AND trigger_comment_id IS NULL
  AND cardinality(coalesced_comment_ids) = 0
  AND context->>'wakeup_id' IS NULL
  AND squad_id IS NULL
  AND EXISTS (
      SELECT 1 FROM issue
      WHERE issue.id = @issue_id
        AND issue.status = @workflow_step
        AND issue.assignee_type = 'agent'
        AND issue.assignee_id = @agent_id
  )
RETURNING *;

-- name: GetWorkflowDirectHandoffTask :one
-- A replay of the same status write is already covered, including after claim
-- or completion. A later visit to the same step has a different issue revision.
SELECT id FROM agent_task_queue
WHERE issue_id = @issue_id
  AND agent_id = @agent_id
  AND squad_id IS NULL
  AND context->>'workflow_handoff_revision' = sqlc.arg('issue_revision')::bigint::text
ORDER BY created_at DESC, id DESC
LIMIT 1;
