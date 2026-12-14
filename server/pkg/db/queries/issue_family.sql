-- name: LockIssueRunFamily :exec
-- Admission and promotion take this lock before reading active runs. A separate
-- statement gives the next reader a fresh snapshot after a concurrent enqueue.
SELECT pg_advisory_xact_lock(hashtextextended(
    'issue-family:' || sqlc.arg('root_id')::uuid::text || ':' || sqlc.arg('agent_id')::uuid::text, 0
));

-- name: ListIssueFamilyRuns :many
-- Same one-level scope as ListActiveTasksByIssueFamily. The advisory CLI's
-- display limit must not hide this agent's orchestrator behind other runs.
SELECT t.id, t.agent_id, t.issue_id, t.status, t.is_leader_task, t.squad_id,
       t.originator_user_id, t.trigger_comment_id, (t.context->>'wakeup_id' IS NOT NULL)::bool AS wakeup,
       i.workspace_id, i.parent_issue_id, i.assignee_type, i.assignee_id, i.project_id,
       EXISTS (SELECT 1 FROM task_supplement_capability cap
               WHERE cap.task_id = t.id AND cap.capability = 'task-supplement-v1') AS can_steer
FROM issue root
JOIN issue i ON i.workspace_id = root.workspace_id AND (i.id = root.id OR i.parent_issue_id = root.id)
JOIN agent_task_queue t ON t.issue_id = i.id
WHERE root.workspace_id = @workspace_id AND root.id = @root_id
  AND t.agent_id = @agent_id AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')
ORDER BY (t.status = 'running') DESC, t.created_at, t.id;

-- name: ListReadyFamilyTasks :many
-- A null deadline keeps family waits out of the timer-based promoter. Only
-- revisit them once their blocker has ended, including after a server restart.
SELECT DISTINCT ON (t.agent_id, COALESCE(i.parent_issue_id, i.id))
       t.id, t.agent_id, t.issue_id, i.workspace_id, i.parent_issue_id
FROM agent_task_queue t
JOIN agent_runtime rt ON rt.id = t.runtime_id AND rt.status = 'online'
JOIN issue i ON i.id = t.issue_id AND i.workspace_id = rt.workspace_id
WHERE t.runtime_id = ANY(@runtime_ids::uuid[])
  AND t.status = 'deferred' AND t.fire_at IS NULL AND t.context->>'family_wait_for' IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM agent_task_queue active
      WHERE active.id = (t.context->>'family_wait_for')::uuid
        AND active.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')
  )
ORDER BY t.agent_id, COALESCE(i.parent_issue_id, i.id), t.priority DESC, t.created_at, t.id;

-- name: PromoteFamilyTask :one
-- Recheck the ordinary pending slot as well as the family admission check.
UPDATE agent_task_queue t
SET status = 'queued', context = NULLIF(t.context - 'family_wait_for' - 'family_steer', '{}'::jsonb)
WHERE t.id = @id AND t.status = 'deferred' AND t.context->>'family_wait_for' IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM agent_task_queue other
      WHERE other.issue_id = t.issue_id AND other.agent_id = t.agent_id
        AND other.comment_thread_id IS NOT DISTINCT FROM t.comment_thread_id
        AND (other.status IN ('queued','dispatched')
             OR (other.status = 'deferred' AND other.context->>'channel_issue_media_pending' = 'true'))
  )
RETURNING t.*;

-- name: ClaimFamilySteer :one
-- The deferred task is the delivery receipt and owns the original trigger.
-- A wakeup's parent comment locates its thread, not the text of its instruction.
WITH next AS MATERIALIZED (
    SELECT f.id, i.id AS issue_id, i.number, i.title, w.issue_prefix, f.handoff_note,
           f.context->>'wakeup_id' AS wakeup_id, c.id AS comment_id, c.content,
           COALESCE(c.author_type, 'agent')::text AS author_type,
           COALESCE(a.name, u.name, 'Multica')::text AS author_name
    FROM agent_task_queue t
    JOIN task_supplement_capability cap ON cap.task_id = t.id AND cap.capability = 'task-supplement-v1'
    JOIN issue host ON host.id = t.issue_id
    JOIN agent_task_queue f ON f.runtime_id = t.runtime_id AND f.agent_id = t.agent_id
    JOIN issue i ON i.id = f.issue_id AND i.workspace_id = host.workspace_id
    JOIN workspace w ON w.id = i.workspace_id
    LEFT JOIN comment c ON c.id = f.trigger_comment_id AND c.issue_id = i.id
        AND c.deleted_at IS NULL AND f.context->>'wakeup_id' IS NULL
    LEFT JOIN agent a ON a.id = c.author_id AND c.author_type = 'agent'
    LEFT JOIN "user" u ON u.id = c.author_id AND c.author_type = 'member'
    WHERE t.id = @task_id AND t.status = 'running'
      AND f.status = 'deferred' AND f.fire_at IS NULL
      AND f.context->>'family_wait_for' = t.id::text AND f.context->>'family_steer' = 'pending'
      AND f.originator_user_id = t.originator_user_id AND i.project_id IS NOT DISTINCT FROM host.project_id
      AND (f.trigger_comment_id IS NULL OR c.id IS NOT NULL OR f.context->>'wakeup_id' IS NOT NULL)
    ORDER BY f.created_at, f.id FOR UPDATE OF f SKIP LOCKED LIMIT 1
), claimed AS (
    UPDATE agent_task_queue f SET context = f.context || '{"family_steer":"delivering"}'::jsonb
    FROM next WHERE f.id = next.id RETURNING f.id
)
SELECT next.id, next.issue_id, next.number, next.title, next.issue_prefix, next.handoff_note,
       COALESCE(next.wakeup_id, '')::text AS wakeup_id, next.comment_id,
       COALESCE(next.content, '')::text AS content, next.author_type, next.author_name
FROM next JOIN claimed ON claimed.id = next.id;

-- name: AckFamilySteer :one
-- Only a successful provider acknowledgement retires the fallback. It never
-- started, so leave it as a system-cancelled plan with a link to the real run.
UPDATE agent_task_queue
SET context = context || jsonb_build_object('family_steer', CASE WHEN @delivered::bool THEN 'joined' ELSE 'failed' END),
    status = CASE WHEN @delivered::bool THEN 'cancelled' ELSE status END,
    cancelled_by_type = CASE WHEN @delivered::bool THEN 'system' ELSE cancelled_by_type END,
    completed_at = CASE WHEN @delivered::bool THEN now() ELSE completed_at END
WHERE id = @id AND status = 'deferred' AND context->>'family_wait_for' = sqlc.arg('task_id')::uuid::text
  AND context->>'family_steer' = 'delivering'
RETURNING *;

-- name: RecordFamilyJoin :exec
UPDATE agent_task_queue SET context = COALESCE(context, '{}'::jsonb) || jsonb_build_object(
    'family_joined', COALESCE(context->'family_joined', '[]'::jsonb) || @entry::jsonb
) WHERE id = @task_id;
