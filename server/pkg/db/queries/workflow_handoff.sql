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
    OR (sqlc.arg('assignee_type')::text = 'squad' AND squad_id = @assignee_id)
  )
ORDER BY created_at DESC, id DESC;

-- name: LockIssueForWorkflowHandoff :one
-- Prevent step changes until this handoff has been admitted.
SELECT status, assignee_type, assignee_id, project_id FROM issue WHERE id = $1 FOR SHARE;

-- name: GetIssueWorkflowEntryRevision :one
SELECT COALESCE((SELECT revision FROM issue_workflow_entry WHERE issue_id = $1), 0)::bigint;

-- name: FindQueuedDirectWorkflowHandoffRun :one
-- Match claim order. Wakeups and squad runs retain their own workflow binding.
SELECT id FROM agent_task_queue
WHERE issue_id = @issue_id
  AND agent_id = @agent_id
  AND status = 'queued'
  AND squad_id IS NULL
  AND context->>'wakeup_id' IS NULL
  AND (COALESCE(sqlc.narg(head_sha)::text, '') = '' OR context->>'head_sha' = sqlc.narg(head_sha)::text)
ORDER BY priority DESC, created_at ASC, id ASC
LIMIT 1;

-- name: RebindQueuedDirectWorkflowHandoffRun :one
-- If claim wins the row lock and dispatches the run, the update does nothing.
UPDATE agent_task_queue
SET workflow_step = @workflow_step,
    context = COALESCE(context, '{}'::jsonb) || jsonb_build_object(
        'workflow_handoff_revision', sqlc.arg(issue_revision)::bigint,
        'workflow_handoff_actor_id', sqlc.narg(actor_id)::uuid
    )
WHERE id = @id AND status = 'queued'
RETURNING id;

-- name: FindDirectWorkflowHandoffRun :one
-- An already admitted newer handoff also supersedes a late write.
SELECT id FROM agent_task_queue
WHERE issue_id = @issue_id AND agent_id = @agent_id AND squad_id IS NULL
  AND (context->>'workflow_handoff_revision')::bigint >= sqlc.arg(issue_revision)::bigint
  AND NOT (status = 'cancelled' AND COALESCE(context ? 'comment_change_cancelled_task_id', FALSE))
LIMIT 1;
