-- name: ReserveTaskComment :execrows
-- A parent deleted before completion has already withdrawn the reply.
-- Hold a live parent until the reservation commits, so a later deletion
-- sees it. Completion owns the task: retry instead of waiting on a delete
-- that may in turn need that task.
INSERT INTO task_comment_delivery (workspace_id, issue_id, task_id, comment_id, parent_id, draft, confirmed)
SELECT @workspace_id, @issue_id, @task_id, @comment_id, sqlc.narg(parent_id)::uuid, @draft::text, TRUE
WHERE sqlc.narg(parent_id)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM comment c
    WHERE c.id = sqlc.narg(parent_id)::uuid AND c.issue_id = @issue_id
      AND c.workspace_id = @workspace_id AND c.deleted_at IS NULL
    FOR SHARE NOWAIT
);

-- name: GetTaskCommentDelivery :one
SELECT * FROM task_comment_delivery
WHERE workspace_id = @workspace_id AND issue_id = @issue_id
  AND task_id = @task_id AND comment_id = @comment_id;

-- name: FinishTaskCommentDraft :execrows
UPDATE task_comment_delivery
SET draft = NULL, parent_id = NULL, comment_revision = @revision::bigint,
    content_hash = sha256(convert_to(draft, 'UTF8')), next_attempt_at = now()
WHERE workspace_id = @workspace_id AND task_id = @task_id AND comment_id = @comment_id
  AND draft IS NOT NULL;

-- name: RecordTaskCommentHandoff :exec
-- The POST owns the idempotency receipt and can be blocking completion.
-- Do not wait on the run lock here. Recheck its status at dispatch.
INSERT INTO task_comment_delivery (workspace_id, issue_id, task_id, comment_id, comment_revision, content_hash)
SELECT c.workspace_id, c.issue_id, t.id, c.id, c.revision, sha256(convert_to(c.content, 'UTF8'))
FROM comment c
JOIN agent_task_queue t ON t.id = c.source_task_id AND t.agent_id = c.author_id AND t.issue_id = c.issue_id
WHERE c.workspace_id = @workspace_id AND c.id = @comment_id AND t.status = 'running';

-- name: ConfirmTaskCommentHandoff :exec
-- Only the winning completion can extend authority to this exact POST.
-- A replica from before reply recovery may have saved just the receipt.
INSERT INTO task_comment_delivery AS d (workspace_id, issue_id, task_id, comment_id, comment_revision, content_hash, confirmed)
-- A receipt for the original POST covers revision 1, even after a pin.
SELECT c.workspace_id, c.issue_id, c.source_task_id, c.id, 1, sha256(convert_to(c.content, 'UTF8')), TRUE
FROM comment_idempotency_receipt r
JOIN comment c ON c.id = r.comment_id AND c.workspace_id = r.workspace_id AND c.issue_id = r.issue_id
WHERE r.workspace_id = @workspace_id AND r.actor_type = 'agent' AND r.actor_id = @agent_id
  AND r.idempotency_key = @idempotency_key AND r.issue_id = @issue_id
  AND c.source_task_id = @task_id AND c.author_type = r.actor_type AND c.author_id = r.actor_id
  AND c.type = 'comment' AND c.parent_id IS NOT DISTINCT FROM sqlc.narg(parent_id)::uuid
  AND c.content = @content AND c.deleted_at IS NULL
ON CONFLICT (comment_id) DO UPDATE SET confirmed = TRUE
WHERE d.task_id = EXCLUDED.task_id AND d.content_hash = EXCLUDED.content_hash;

-- name: GetTaskCommentHandoff :one
-- Read the run and confirmation in the same snapshot. Completion can race
-- the original POST immediately after the receipt commits.
-- Return the marker even if the run was collected or a new edit changed
-- its source task. Neither can dispatch the POST, so retire it.
SELECT d.comment_revision::bigint AS revision, COALESCE(t.status, '')::text AS status, t.originator_user_id, d.confirmed,
       (d.content_hash = sha256(convert_to(@content::text, 'UTF8')))::boolean AS input_matches
FROM task_comment_delivery d
LEFT JOIN agent_task_queue t ON t.id = d.task_id AND t.issue_id = d.issue_id
    AND t.id = @task_id AND t.agent_id = @agent_id
WHERE d.workspace_id = @workspace_id AND d.issue_id = @issue_id AND d.comment_id = @comment_id
  AND d.comment_revision IS NOT NULL;

-- name: FinishTaskCommentHandoff :exec
DELETE FROM task_comment_delivery
WHERE workspace_id = @workspace_id AND comment_id = @comment_id AND comment_revision = @revision::bigint;

-- name: ClaimTaskCommentHandoff :one
-- Claim only the next attempt. If a slow handoff runs the sweep out of
-- time, every unstarted item keeps its place ahead of that retry.
WITH due AS (
    SELECT comment_id FROM task_comment_delivery
    -- Match the false side of the due index's draft predicate.
    WHERE (comment_revision IS NULL) IS FALSE AND next_attempt_at <= now()
    ORDER BY next_attempt_at, comment_id LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE task_comment_delivery d SET next_attempt_at = now() + interval '30 seconds'
FROM due WHERE due.comment_id = d.comment_id
RETURNING d.workspace_id, d.issue_id, d.comment_id, d.comment_revision::bigint AS revision;

-- name: IsTaskCommentPending :one
SELECT EXISTS (
    SELECT 1 FROM task_comment_delivery
    WHERE workspace_id = @workspace_id AND issue_id = @issue_id AND comment_id = @comment_id
      AND draft IS NOT NULL
);

-- name: ClaimUnreservedTaskCommentDraft :one
-- An older sweep may have retired the reservation after a progress post.
-- As for handoffs, back off only the draft about to be attempted.
WITH due AS (
    SELECT d.comment_id FROM task_comment_delivery d
    WHERE d.comment_revision IS NULL AND d.next_attempt_at <= now()
      AND NOT EXISTS (
          SELECT 1 FROM issue_pending_report p
          WHERE p.workspace_id = d.workspace_id AND p.issue_id = d.issue_id AND p.comment_id = d.comment_id
      )
    ORDER BY d.next_attempt_at, d.comment_id LIMIT 1
    FOR UPDATE OF d SKIP LOCKED
)
UPDATE task_comment_delivery d SET next_attempt_at = now() + interval '30 seconds'
FROM due WHERE due.comment_id = d.comment_id
RETURNING d.*;
