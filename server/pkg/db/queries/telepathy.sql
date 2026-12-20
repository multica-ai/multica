-- Telepathy: a live run messages its person mid-turn (see migration 1078).

-- name: CreateTelepathyMessage :one
INSERT INTO telepathy_message (
    id, workspace_id, task_id, agent_id, issue_id, comment_id,
    chat_session_id, chat_message_id, recipient_id, source, kind, sensitive_reply
) VALUES (
    @id, @workspace_id, @task_id, @agent_id, sqlc.narg(issue_id), sqlc.narg(comment_id),
    sqlc.narg(chat_session_id), sqlc.narg(chat_message_id), sqlc.narg(recipient_id), @source, @kind, @sensitive_reply
)
RETURNING *;

-- name: GetTelepathyMessageInWorkspace :one
SELECT * FROM telepathy_message WHERE id = @id AND workspace_id = @workspace_id;

-- name: LockTelepathyMessage :one
SELECT * FROM telepathy_message WHERE id = @id AND workspace_id = @workspace_id FOR UPDATE;

-- name: ListTelepathyForComments :many
-- Carrier comments and reply comments in one read. task_status tells the
-- card whether a reply still reaches the live run.
SELECT m.*, t.status AS task_status
FROM telepathy_message m
LEFT JOIN agent_task_queue t ON t.id = m.task_id
WHERE m.workspace_id = @workspace_id
  AND (m.comment_id = ANY(@comment_ids::uuid[])
       OR (m.replied_at IS NOT NULL AND COALESCE(m.reply_comment_id, m.reply_chat_message_id) = ANY(@comment_ids::uuid[])));

-- name: ListTelepathyForChatMessages :many
SELECT m.*, t.status AS task_status
FROM telepathy_message m
LEFT JOIN agent_task_queue t ON t.id = m.task_id
WHERE m.workspace_id = @workspace_id
  AND (m.chat_message_id = ANY(@message_ids::uuid[])
       OR (m.replied_at IS NOT NULL AND COALESCE(m.reply_comment_id, m.reply_chat_message_id) = ANY(@message_ids::uuid[])));

-- name: SetTelepathyWait :exec
-- A --wait caller holds a request until wait_until. A reply that lands
-- before then goes to that caller instead of into the turn.
UPDATE telepathy_message SET wait_until = sqlc.narg(wait_until)
WHERE id = @id AND workspace_id = @workspace_id;

-- name: RecordTelepathyReply :one
-- The first reply is the answer. A later reply under the same card is routed
-- the same way but not recorded here.
UPDATE telepathy_message
SET reply_author_id = @reply_author_id,
    reply_comment_id = sqlc.narg(reply_comment_id),
    reply_chat_message_id = sqlc.narg(reply_chat_message_id),
    reply_sensitive = @reply_sensitive,
    reply_value = sqlc.narg(reply_value),
    reply_delivery = @reply_delivery,
    replied_at = now()
WHERE id = @id AND workspace_id = @workspace_id AND replied_at IS NULL
RETURNING *;

-- name: TakeTelepathyReplyValue :one
-- A sensitive value is handed to the run once and then forgotten.
WITH old AS (
    SELECT id, reply_value FROM telepathy_message
    WHERE telepathy_message.id = @id AND telepathy_message.workspace_id = @workspace_id
    FOR UPDATE
)
UPDATE telepathy_message t SET reply_value = NULL
FROM old WHERE t.id = old.id
RETURNING COALESCE(old.reply_value, '')::text AS reply_value;

-- name: GetTelepathyByReply :one
SELECT * FROM telepathy_message
WHERE workspace_id = @workspace_id AND replied_at IS NOT NULL
  AND COALESCE(reply_comment_id, reply_chat_message_id) = @reply_id;

-- name: DeleteTelepathyMessagesByWorkspace :exec
DELETE FROM telepathy_message WHERE workspace_id = $1;

-- name: GetTelepathyMessage :one
SELECT * FROM telepathy_message WHERE id = $1;
