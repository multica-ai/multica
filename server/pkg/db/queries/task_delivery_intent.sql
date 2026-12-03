-- name: RegisterTaskDeliveryIntent :one
INSERT INTO task_delivery_intent (workspace_id, idempotency_key, task_id, issue_id, kind, fingerprint, payload)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (workspace_id, idempotency_key) DO UPDATE
SET attempts = task_delivery_intent.attempts + 1
WHERE task_delivery_intent.task_id = excluded.task_id
  AND task_delivery_intent.issue_id = excluded.issue_id
  AND task_delivery_intent.kind = excluded.kind
  AND task_delivery_intent.fingerprint = excluded.fingerprint
RETURNING *;

-- name: LockTaskDeliveryIntent :one
SELECT state, result_id FROM task_delivery_intent
WHERE workspace_id = $1 AND idempotency_key = $2
FOR UPDATE;

-- name: GetTaskDeliveryIntent :one
SELECT * FROM task_delivery_intent
WHERE workspace_id = $1 AND idempotency_key = $2;

-- name: HasTaskCommentDelivery :one
SELECT EXISTS (SELECT 1 FROM task_delivery_intent WHERE task_id = $1 AND issue_id = $2 AND kind = 'comment');

-- name: ListTaskDeliveryIntents :many
SELECT workspace_id, idempotency_key, task_id, issue_id, kind, fingerprint, payload, state, result_id, attempts, last_error
FROM task_delivery_intent
WHERE task_id = $1
ORDER BY idempotency_key;

-- name: ListPendingTaskCommentDeliveries :many
SELECT workspace_id, idempotency_key, task_id, issue_id, kind, fingerprint, payload, state, result_id, attempts, last_error
FROM task_delivery_intent
WHERE task_id = $1 AND kind = 'comment' AND state = 'pending'
ORDER BY idempotency_key;

-- name: DeliverTaskDeliveryIntent :exec
UPDATE task_delivery_intent SET state = 'delivered', result_id = $3, last_error = NULL
WHERE workspace_id = $1 AND idempotency_key = $2;

-- name: NoteTaskDeliveryFailure :exec
UPDATE task_delivery_intent SET last_error = $3
WHERE workspace_id = $1 AND idempotency_key = $2 AND state = 'pending';

-- name: ReviewTaskDeliveryIntent :exec
UPDATE task_delivery_intent SET state = 'needs_review', last_error = 'issue baseline changed'
WHERE workspace_id = $1 AND idempotency_key = $2;
