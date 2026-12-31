-- name: ReserveTaskComment :exec
INSERT INTO task_comment_delivery (workspace_id, issue_id, task_id, comment_id, parent_id, draft, confirmed)
VALUES (@workspace_id, @issue_id, @task_id, @comment_id, sqlc.narg(parent_id), @draft::text, TRUE);

-- name: GetTaskCommentDelivery :one
SELECT * FROM task_comment_delivery
WHERE workspace_id = @workspace_id AND issue_id = @issue_id
  AND task_id = @task_id AND comment_id = @comment_id;

-- name: FinishTaskCommentDraft :execrows
UPDATE task_comment_delivery
SET draft = NULL, parent_id = NULL, comment_revision = @revision::bigint
WHERE workspace_id = @workspace_id AND task_id = @task_id AND comment_id = @comment_id
  AND draft IS NOT NULL;

-- name: PurgeTaskCommentDrafts :exec
-- A concurrent poster must still own this draft in the transaction that
-- writes the comment. A log purge or parent deletion that gets here first
-- withdraws only the affected drafts and their notification reservations.
WITH withdrawn AS (
    DELETE FROM task_comment_delivery
    WHERE workspace_id = @workspace_id AND draft IS NOT NULL
      AND (task_id = sqlc.narg(task_id)::uuid
           OR (issue_id = sqlc.narg(issue_id)::uuid AND parent_id = sqlc.narg(parent_id)::uuid))
    RETURNING issue_id, comment_id, task_id
)
DELETE FROM issue_pending_report p USING withdrawn w
WHERE p.issue_id = w.issue_id AND p.comment_id = w.comment_id
  AND p.workspace_id = @workspace_id AND p.owed_by_task_id = w.task_id AND NOT p.reply_posted;

-- name: RecordTaskCommentHandoff :exec
-- The POST owns the idempotency receipt and can be blocking completion.
-- Do not wait on the run lock here. Recheck its status at dispatch.
INSERT INTO task_comment_delivery (workspace_id, issue_id, task_id, comment_id, comment_revision)
SELECT c.workspace_id, c.issue_id, t.id, c.id, c.revision
FROM comment c
JOIN agent_task_queue t ON t.id = c.source_task_id AND t.agent_id = c.author_id AND t.issue_id = c.issue_id
WHERE c.workspace_id = @workspace_id AND c.id = @comment_id AND t.status = 'running';

-- name: ConfirmTaskCommentHandoff :exec
-- Only the winning completion can extend authority to this exact POST.
-- A replica from before reply recovery may have saved just the receipt.
INSERT INTO task_comment_delivery AS d (workspace_id, issue_id, task_id, comment_id, comment_revision, confirmed)
SELECT c.workspace_id, c.issue_id, c.source_task_id, c.id, c.revision, TRUE
FROM comment_idempotency_receipt r
JOIN comment c ON c.id = r.comment_id AND c.workspace_id = r.workspace_id AND c.issue_id = r.issue_id
WHERE r.workspace_id = @workspace_id AND r.actor_type = 'agent' AND r.actor_id = @agent_id
  AND r.idempotency_key = @idempotency_key AND r.issue_id = @issue_id
  AND c.source_task_id = @task_id AND c.author_type = r.actor_type AND c.author_id = r.actor_id
  AND c.type = 'comment' AND c.revision = 1 AND c.parent_id IS NOT DISTINCT FROM sqlc.narg(parent_id)::uuid
  AND c.content = @content AND c.deleted_at IS NULL
ON CONFLICT (comment_id) DO UPDATE SET confirmed = TRUE
WHERE d.task_id = EXCLUDED.task_id AND d.comment_revision = EXCLUDED.comment_revision;

-- name: GetTaskCommentHandoff :one
-- Read the run and confirmation in the same snapshot. Completion can race
-- the original POST immediately after the receipt commits.
SELECT d.comment_revision::bigint AS revision, t.status, t.originator_user_id, d.confirmed
FROM task_comment_delivery d JOIN agent_task_queue t ON t.id = d.task_id AND t.issue_id = d.issue_id
WHERE d.workspace_id = @workspace_id AND d.issue_id = @issue_id AND d.comment_id = @comment_id
  AND d.task_id = @task_id AND t.agent_id = @agent_id AND d.comment_revision IS NOT NULL;

-- name: FinishTaskCommentHandoff :exec
DELETE FROM task_comment_delivery
WHERE workspace_id = @workspace_id AND comment_id = @comment_id AND comment_revision = @revision::bigint;

-- name: ClaimTaskCommentHandoffs :many
-- The per-recipient obligation owns the dispatch lease. Space out scans of
-- unfinished handoffs so a stopped replica cannot starve other comments.
WITH due AS (
    SELECT comment_id FROM task_comment_delivery
    WHERE comment_revision IS NOT NULL AND next_attempt_at <= now()
    ORDER BY next_attempt_at, comment_id LIMIT @batch_size::int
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

-- name: ListUnreservedTaskCommentDrafts :many
-- A pre-upgrade sweeper can retire the report after seeing a progress
-- update. Only a successful write or explicit purge consumes the draft.
SELECT d.* FROM task_comment_delivery d
WHERE d.draft IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM issue_pending_report p WHERE p.issue_id = d.issue_id AND p.comment_id = d.comment_id
)
ORDER BY d.next_attempt_at, d.comment_id
LIMIT @row_limit;
