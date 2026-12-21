-- name: CreateAttachment :one
-- Takes the workspace write fence (see LockWorkspaceForDelete), then the FOR
-- KEY SHARE locks the legacy foreign keys used to take on the row's owners:
-- chat_session_id has no foreign key to lean on (MUL-11572), so a chat upload
-- locks its session, after the workspace (teardown's workspace -> chat_session
-- order), and writes no row (pgx.ErrNoRows) once the session is gone. An
-- upload on an issue or a comment locks those (MUL-11573), which conflicts
-- with an issue delete's FOR UPDATE and with the DELETE of the comment, so it
-- waits, finds its owner gone and writes nothing. A comment upload already
-- holds the issue and comment locks (withLiveCommentLock), so these add no
-- wait there.
WITH inserted AS (
  INSERT INTO attachment (
    id, workspace_id, issue_id, comment_id, chat_session_id, task_id, source_context_id,
    uploader_type, uploader_id, filename, url, content_type, size_bytes,
    width, height
  )
  SELECT
    $1, $2, sqlc.narg(issue_id), sqlc.narg(comment_id), sqlc.narg(chat_session_id), sqlc.narg(task_id), sqlc.narg(source_context_id),
    $3, $4, $5, $6, $7, $8,
    sqlc.narg(width), sqlc.narg(height)
  WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $2 FOR KEY SHARE)
    AND (sqlc.narg(chat_session_id)::uuid IS NULL OR EXISTS (
      SELECT 1 FROM chat_session WHERE chat_session.id = sqlc.narg(chat_session_id) FOR KEY SHARE
    ))
    AND (sqlc.narg(issue_id)::uuid IS NULL
         OR EXISTS (SELECT 1 FROM issue WHERE issue.id = sqlc.narg(issue_id) FOR KEY SHARE))
    AND (sqlc.narg(comment_id)::uuid IS NULL
         OR EXISTS (SELECT 1 FROM comment WHERE comment.id = sqlc.narg(comment_id) FOR KEY SHARE))
  RETURNING *
), bumped_issue AS (
  UPDATE issue
  SET revision = revision + 1
  WHERE id IN (SELECT issue_id FROM inserted WHERE issue_id IS NOT NULL)
  RETURNING revision
), bumped_comment AS (
  UPDATE comment
  SET revision = revision + 1
  WHERE id IN (SELECT comment_id FROM inserted WHERE comment_id IS NOT NULL)
  RETURNING revision
)
SELECT inserted.*,
       COALESCE((SELECT revision FROM bumped_issue), 0)::bigint AS issue_revision,
       COALESCE((SELECT revision FROM bumped_comment), 0)::bigint AS comment_revision
FROM inserted;

-- name: ListAttachmentsByIssue :many
SELECT * FROM attachment
WHERE issue_id = $1 AND workspace_id = $2
ORDER BY created_at ASC;

-- name: GetAttachment :one
SELECT * FROM attachment
WHERE id = $1 AND workspace_id = $2;

-- name: GetAttachmentByIDOnly :one
-- Used by the download endpoint, which derives workspace context from the
-- attachment row itself rather than from request headers/query params. The
-- caller still has to verify the requester is a member of the returned
-- workspace_id before serving the bytes — this query is access-neutral on
-- purpose so a self-contained URL like /api/attachments/{id}/download can
-- work as a native <img>/<video> resource load (no header attachment).
SELECT * FROM attachment
WHERE id = $1;

-- name: ListAttachmentsByCommentIDs :many
SELECT * FROM attachment
WHERE comment_id = ANY($1::uuid[]) AND workspace_id = $2
ORDER BY created_at ASC;

-- name: ListSourceContextIssueAttachments :many
-- Source snapshots keep issue-owned attachments separate from comment-owned
-- attachments. In this schema a comment attachment retains issue_id, so the
-- generic ListAttachmentsByIssue query is intentionally too broad here.
SELECT * FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND issue_id = sqlc.arg(issue_id)
  AND comment_id IS NULL
  AND source_context_id IS NULL
ORDER BY created_at ASC, id ASC;

-- name: ListSourceContextCommentAttachments :many
-- The issue predicate is a defense-in-depth owner guard for damaged rows; the
-- comment ids were already derived from the guarded thread history.
SELECT * FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND issue_id = sqlc.arg(issue_id)
  AND comment_id = ANY(sqlc.arg(comment_ids)::uuid[])
  AND source_context_id IS NULL
ORDER BY created_at ASC, id ASC;

-- name: ListAttachmentURLsByIssueOrComments :many
-- Runs once per deleted issue while the delete transaction holds the
-- workspace's issue-blocker graph lock. Written as two index lookups: an OR of
-- the issue and its comments' subquery made the planner scan the whole
-- attachment table (MUL-11359). The second branch skips rows the first already
-- returned, so each attachment appears once, as before.
SELECT a.url FROM attachment a
WHERE a.issue_id = $1
UNION ALL
SELECT a.url FROM attachment a
JOIN comment c ON c.id = a.comment_id
WHERE c.issue_id = $1
  AND a.issue_id IS DISTINCT FROM $1;

-- name: DeleteCommentAttachments :many
-- Part of the comment delete transaction: removes the attachments of the
-- comments it deleted or tombstoned and returns their storage URLs for cleanup
-- after commit. It replaces the ON DELETE CASCADE of attachment.comment_id
-- (MUL-11572).
DELETE FROM attachment
WHERE comment_id = ANY(@comment_ids::uuid[]) AND workspace_id = @workspace_id
RETURNING url;

-- name: LinkAttachmentsToComment :exec
-- An unbound upload is a draft and joins only its own uploader's comment
-- (MUL-9420): a guest's file taken off its comment must not be adoptable by
-- anyone else who learns its id.
UPDATE attachment
SET comment_id = sqlc.arg(comment_id),
    issue_id = sqlc.arg(issue_id)
WHERE workspace_id = sqlc.arg(workspace_id)
  AND (issue_id = sqlc.arg(issue_id) OR (
    issue_id IS NULL
    AND chat_session_id IS NULL
    AND chat_message_id IS NULL
    AND task_id IS NULL
    AND uploader_type = sqlc.arg(uploader_type)
    AND uploader_id = sqlc.arg(uploader_id)
  ))
  AND comment_id IS NULL
  AND source_context_id IS NULL
  AND id = ANY(sqlc.arg(attachment_ids)::uuid[]);

-- name: ReplaceCommentAttachments :execrows
-- A file removed from the comment stays an issue attachment, except a guest's
-- (MUL-9420): a guest attaches files only through its comments, so its file
-- goes back to being its unbound draft rather than staying on the issue.
UPDATE attachment
SET comment_id = CASE
  WHEN id = ANY(sqlc.arg(attachment_ids)::uuid[]) THEN $1
  ELSE NULL
END,
issue_id = CASE
  WHEN id = ANY(sqlc.arg(attachment_ids)::uuid[]) THEN issue_id
  WHEN uploader_type = 'member' AND EXISTS (
    SELECT 1 FROM member m
    WHERE m.workspace_id = attachment.workspace_id
      AND m.user_id = attachment.uploader_id
      AND m.role = 'guest'
  ) THEN NULL
  ELSE issue_id
END
WHERE issue_id = $2
  AND source_context_id IS NULL
  AND (
    (comment_id = $1 AND NOT id = ANY(sqlc.arg(attachment_ids)::uuid[]))
    OR (comment_id IS NULL AND id = ANY(sqlc.arg(attachment_ids)::uuid[]))
  );

-- name: BindUploaderDraftAttachmentsToIssue :execrows
-- A comment edit's own drafts: attachments the editor uploaded that are not
-- bound to anything yet (a guest's uploads stay unbound until a comment takes
-- them, MUL-9420) join the comment's issue, so ReplaceCommentAttachments can
-- link them in the same transaction.
UPDATE attachment
SET issue_id = sqlc.arg(issue_id)
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(attachment_ids)::uuid[])
  AND issue_id IS NULL
  AND comment_id IS NULL
  AND chat_session_id IS NULL
  AND chat_message_id IS NULL
  AND task_id IS NULL
  AND source_context_id IS NULL
  AND uploader_type = sqlc.arg(uploader_type)
  AND uploader_id = sqlc.arg(uploader_id);

-- name: LinkAttachmentsToChatMessage :many
-- Neither the session nor the message has a foreign key to lean on
-- (MUL-11572): the statement takes FOR KEY SHARE on both, as the keys did, and
-- links nothing once either is gone.
UPDATE attachment
SET chat_message_id = sqlc.arg(chat_message_id),
    chat_session_id = sqlc.arg(chat_session_id)
WHERE attachment.workspace_id = sqlc.arg(workspace_id)
  AND issue_id IS NULL
  AND comment_id IS NULL
  AND chat_message_id IS NULL
  AND source_context_id IS NULL
  AND (
    chat_session_id IS NULL
    OR chat_session_id = sqlc.arg(chat_session_id)
  )
  AND uploader_type = sqlc.arg(uploader_type)
  AND uploader_id = sqlc.arg(uploader_id)
  AND id = ANY(sqlc.arg(attachment_ids)::uuid[])
  AND EXISTS (
    SELECT 1 FROM chat_session WHERE chat_session.id = sqlc.arg(chat_session_id) FOR KEY SHARE
  )
  AND EXISTS (
    SELECT 1 FROM chat_message WHERE chat_message.id = sqlc.arg(chat_message_id) FOR KEY SHARE
  )
RETURNING id;

-- name: DetachAttachmentsFromUserChatMessageByTask :many
-- When an empty chat task is cancelled, its user message is deleted, and the
-- delete takes the message's attachments with it (DeleteChatMessageAttachments),
-- so without this a restored draft could never re-bind them. Detach first
-- (chat_message_id -> NULL, keep chat_session_id) so the rows survive as
-- workspace/session-scoped unattached attachments and re-send can re-link them.
UPDATE attachment
SET chat_message_id = NULL
WHERE chat_message_id IN (
  SELECT id FROM chat_message WHERE chat_message.task_id = $1 AND role = 'user'
)
RETURNING *;

-- name: DetachAttachmentsFromChatMessage :many
-- Detaches attachments bound to one specific user chat message before moving
-- that message into chat_draft_restore without disturbing other messages on
-- the same running turn (e.g., an undelivered mid-turn supplement).
UPDATE attachment
SET chat_message_id = NULL
WHERE chat_message_id = $1
RETURNING *;

-- name: CountUnboundChatAttachmentsForTask :one
-- How many attachments the agent produced for this chat task that are still
-- unbound to any owner. Lets CompleteTask create an assistant message (and
-- bind them) even when the agent's text output was empty but it uploaded files.
SELECT COUNT(*) FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND task_id = sqlc.arg(task_id)
  AND issue_id IS NULL
  AND comment_id IS NULL
  AND chat_message_id IS NULL
  AND source_context_id IS NULL;

-- name: BindChatAttachmentsToMessage :many
-- Bind a chat agent's task-scoped attachments to the assistant reply it just
-- produced. Only rows still unclaimed by any owner (issue/comment/chat_message)
-- are eligible, so an attachment already linked elsewhere is never stolen.
-- Returns the bound ids for logging. Locks the message FOR KEY SHARE as the
-- dropped attachment.chat_message_id foreign key did (MUL-11572).
UPDATE attachment
SET chat_message_id = sqlc.arg(chat_message_id)
WHERE attachment.workspace_id = sqlc.arg(workspace_id)
  AND attachment.task_id = sqlc.arg(task_id)
  AND issue_id IS NULL
  AND comment_id IS NULL
  AND chat_message_id IS NULL
  AND source_context_id IS NULL
  AND EXISTS (
    SELECT 1 FROM chat_message WHERE chat_message.id = sqlc.arg(chat_message_id) FOR KEY SHARE
  )
RETURNING id;

-- name: DeleteChatMessageAttachments :many
-- Replaces the ON DELETE CASCADE of attachment.chat_message_id for a message
-- deleted on its own (a removed chat input, a silent wakeup turn's hidden row).
-- Run it before the message delete: while the key still cascades, that delete
-- would take the files first and their URLs would be lost. Lock the message
-- before this (LockUserChatInputByTask), so a writer binding a file to it has
-- committed. Returns the storage URLs for cleanup after commit.
DELETE FROM attachment
WHERE chat_message_id = ANY(@chat_message_ids::uuid[])
RETURNING url;

-- name: ListAttachmentsByChatMessage :many
SELECT * FROM attachment
WHERE chat_message_id = $1 AND workspace_id = $2
ORDER BY created_at ASC;

-- name: ListAttachmentsByChatMessageIDs :many
SELECT * FROM attachment
WHERE chat_message_id = ANY($1::uuid[]) AND workspace_id = $2
ORDER BY created_at ASC;

-- name: LockAttachmentsForIssueLink :many
-- Issue updates bind attachments and then touch the owner row. Only rows that
-- belong to no issue yet are eligible, and nothing reaches those through an
-- issue — not teardown's cascade, not DeleteAttachment, which takes the owning
-- issue first — so locking them before the owner cannot deadlock.
-- Attachments that DO belong to the issue are locked after it; see
-- LockAttachmentsForCommentLink.
SELECT id FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND issue_id IS NULL
  AND source_context_id IS NULL
  AND id = ANY(sqlc.arg(attachment_ids)::uuid[])
ORDER BY id
FOR UPDATE;

-- name: LockUnboundAttachmentsForCommentLink :many
-- Like issue updates, comment creation locks ownerless uploads before the
-- issue row. Once it takes the issue, it locks existing issue children below.
-- This keeps both upload adoption and owner-first deletion in the same order.
-- Only the comment author's own uploads qualify (see LinkAttachmentsToComment).
SELECT id FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND issue_id IS NULL
  AND comment_id IS NULL
  AND chat_session_id IS NULL
  AND chat_message_id IS NULL
  AND task_id IS NULL
  AND source_context_id IS NULL
  AND uploader_type = sqlc.arg(uploader_type)
  AND uploader_id = sqlc.arg(uploader_id)
  AND id = ANY(sqlc.arg(attachment_ids)::uuid[])
ORDER BY id
FOR UPDATE;

-- name: ListCommentAttachmentIDsAmong :many
-- Which of attachment_ids are attached to the comment: an edit checks that
-- it got every file it asked for before committing.
SELECT id FROM attachment
WHERE comment_id = sqlc.arg(comment_id)
  AND workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(attachment_ids)::uuid[]);

-- name: LockAttachmentsForCommentLink :many
-- CreateComment binds attachments in the transaction that created the comment,
-- after the CreateComment statement has taken the issue row: issue -> comment
-- -> child, the order every owner-first mutation here uses. This pins the
-- requested set under that lock and returns the ids still eligible, so the
-- caller can refuse before the comment is committed when a requested
-- attachment was deleted while the issue lock was contended.
-- Ownerless uploads are already pinned by LockUnboundAttachmentsForCommentLink.
SELECT id FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND issue_id = sqlc.arg(issue_id)
  AND comment_id IS NULL
  AND source_context_id IS NULL
  AND id = ANY(sqlc.arg(attachment_ids)::uuid[])
ORDER BY id
FOR UPDATE;

-- name: LockAttachmentRow :one
-- Locks an attachment that has no owner to lock instead — a chat, avatar or
-- still-unbound upload. Reading it under its own lock is what keeps it from
-- gaining an owner between the read and the write, which would put the write
-- back in the attachment -> issue order issue teardown deadlocks with.
SELECT * FROM attachment
WHERE id = $1 AND workspace_id = $2
FOR UPDATE;

-- name: LinkAttachmentsToIssue :one
-- Takes the FOR KEY SHARE lock on the issue that the attachment.issue_id
-- foreign key used to take (MUL-11573): issue creation links its uploads after
-- the issue committed, outside any lock on it, so without this an upload could
-- be linked to an issue a concurrent delete has just cleared.
WITH linked AS (
  UPDATE attachment
  SET issue_id = sqlc.arg(issue_id)
  WHERE attachment.workspace_id = sqlc.arg(workspace_id)
    AND attachment.issue_id IS NULL
    AND attachment.source_context_id IS NULL
    AND attachment.id = ANY(sqlc.arg(attachment_ids)::uuid[])
    AND EXISTS (SELECT 1 FROM issue WHERE issue.id = sqlc.arg(issue_id) FOR KEY SHARE)
  RETURNING attachment.issue_id
), bumped_issue AS (
  UPDATE issue
  SET revision = revision + 1,
      updated_at = now()
  WHERE id = sqlc.arg(issue_id)
    AND sqlc.arg(bump_revision)::boolean
    AND EXISTS (SELECT 1 FROM linked)
  RETURNING revision
)
SELECT COUNT(*)::bigint AS linked_count,
       COALESCE((SELECT revision FROM bumped_issue), 0)::bigint AS issue_revision
FROM linked;

-- name: DeleteAttachment :one
WITH deleted AS (
  DELETE FROM attachment
  WHERE attachment.id = $1 AND attachment.workspace_id = $2
    AND attachment.source_context_id IS NULL
  RETURNING issue_id, comment_id
), bumped_issue AS (
  UPDATE issue
  SET revision = revision + 1
  WHERE id IN (SELECT issue_id FROM deleted WHERE issue_id IS NOT NULL)
  RETURNING revision
), bumped_comment AS (
  UPDATE comment
  SET revision = revision + 1
  WHERE id IN (SELECT comment_id FROM deleted WHERE comment_id IS NOT NULL)
  RETURNING revision
)
SELECT EXISTS(SELECT 1 FROM deleted) AS changed,
       COALESCE((SELECT revision FROM bumped_issue), 0)::bigint AS issue_revision,
       COALESCE((SELECT revision FROM bumped_comment), 0)::bigint AS comment_revision;

-- name: ListAttachmentsByIDs :many
SELECT * FROM attachment
WHERE id = ANY(sqlc.arg(attachment_ids)::uuid[]) AND workspace_id = sqlc.arg(workspace_id)
ORDER BY created_at ASC;

-- name: CreateSourceContextAttachment :one
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO attachment (
  id, workspace_id, source_context_id, uploader_type, uploader_id,
  filename, url, content_type, size_bytes
)
SELECT
  sqlc.arg(id), sqlc.arg(workspace_id), sqlc.arg(source_context_id),
  sqlc.arg(uploader_type), sqlc.arg(uploader_id), sqlc.arg(filename),
  sqlc.arg(url), sqlc.arg(content_type), sqlc.arg(size_bytes)
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = sqlc.arg(workspace_id) FOR KEY SHARE)
RETURNING *;

-- name: ListAttachmentsBySourceContext :many
SELECT * FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND source_context_id = sqlc.arg(source_context_id)
ORDER BY created_at ASC, id ASC;

-- name: DeleteAttachmentsBySourceContext :many
DELETE FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND source_context_id = sqlc.arg(source_context_id)
RETURNING *;

-- name: ListSourceContextAttachmentURLsByWorkspace :many
SELECT url FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND source_context_id IS NOT NULL
ORDER BY id;

-- name: DeleteSourceContextAttachmentsByWorkspace :exec
DELETE FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND source_context_id IS NOT NULL;

-- name: SumWorkspaceAttachmentBytes :one
-- Attachment bytes a workspace holds, for its storage limit (MUL-9489). Every
-- row counts, whatever owns it; thumbnails are not attachment rows. An
-- index-only scan on idx_attachment_workspace_size.
SELECT COALESCE(SUM(size_bytes), 0)::bigint AS used_bytes
FROM attachment
WHERE workspace_id = sqlc.arg(workspace_id);

-- name: ListAttachmentsByComment :many
SELECT * FROM attachment
WHERE comment_id = $1 AND workspace_id = $2
ORDER BY created_at ASC;

-- name: SummarizeClosedIssueAttachmentsBefore :one
-- What the storage cleanup would free (MUL-11338): attachments uploaded before
-- created_before to an issue that is done or closed, or to a comment on one.
-- An attachment belongs to its comment's issue when it has a comment: one
-- whose issue_id names another issue, or that is also bound to a chat, is
-- never counted, and a comment attachment without an issue_id is counted
-- through its comment. Docs images, avatars, chat files and captured
-- source-context copies never qualify.
--
-- as_of pins the set to what was true then. An issue, or a custom status,
-- changed after as_of is left out, so a cleanup run against a preview's as_of
-- never deletes more than that preview counted: an issue closed meanwhile is
-- not swept in. The built-in done and cancelled keys qualify on their own
-- because a workspace's status catalog is seeded lazily.
WITH closed_issue AS MATERIALIZED (
  SELECT i.id
  FROM issue i
  LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
  WHERE i.workspace_id = sqlc.arg(workspace_id)
    AND i.updated_at <= sqlc.arg(as_of)
    AND (i.status IN ('done', 'cancelled')
         OR (s.category IN ('done', 'closed') AND s.updated_at <= sqlc.arg(as_of)))
), candidate AS (
  SELECT a.id, a.size_bytes, COALESCE(c.issue_id, a.issue_id) AS owner_issue_id
  FROM attachment a
  LEFT JOIN comment c ON c.id = a.comment_id AND c.workspace_id = a.workspace_id
  WHERE a.workspace_id = sqlc.arg(workspace_id)
    AND a.created_at < sqlc.arg(created_before)
    AND a.source_context_id IS NULL
    AND a.chat_session_id IS NULL
    AND a.chat_message_id IS NULL
    AND (a.comment_id IS NULL OR c.id IS NOT NULL)
    AND (a.issue_id IS NULL OR c.id IS NULL OR c.issue_id = a.issue_id)
    AND COALESCE(c.issue_id, a.issue_id) IN (SELECT id FROM closed_issue)
)
SELECT COUNT(*)::bigint AS attachment_count,
       COUNT(DISTINCT owner_issue_id)::bigint AS issue_count,
       COALESCE(SUM(size_bytes), 0)::bigint AS total_bytes
FROM candidate;

-- name: DeleteClosedIssueAttachmentsBefore :many
-- Deletes up to batch_size of the attachments SummarizeClosedIssueAttachmentsBefore
-- counts for the same arguments, and returns what the caller needs after
-- commit: the storage URL and size to delete and report, and the issue and
-- comment whose revisions and caches must move. It locks only attachment
-- rows, never their issue or comment, and SKIP LOCKED means it never waits on
-- one either: a row another writer holds is left for that writer, so this
-- cannot close a lock cycle with the owner-first paths. The caller counts
-- what is left afterwards to report rows it skipped.
WITH closed_issue AS MATERIALIZED (
  SELECT i.id
  FROM issue i
  LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
  WHERE i.workspace_id = sqlc.arg(workspace_id)
    AND i.updated_at <= sqlc.arg(as_of)
    AND (i.status IN ('done', 'cancelled')
         OR (s.category IN ('done', 'closed') AND s.updated_at <= sqlc.arg(as_of)))
), candidate AS (
  SELECT a.id, a.size_bytes, COALESCE(c.issue_id, a.issue_id) AS owner_issue_id
  FROM attachment a
  LEFT JOIN comment c ON c.id = a.comment_id AND c.workspace_id = a.workspace_id
  WHERE a.workspace_id = sqlc.arg(workspace_id)
    AND a.created_at < sqlc.arg(created_before)
    AND a.source_context_id IS NULL
    AND a.chat_session_id IS NULL
    AND a.chat_message_id IS NULL
    AND (a.comment_id IS NULL OR c.id IS NOT NULL)
    AND (a.issue_id IS NULL OR c.id IS NULL OR c.issue_id = a.issue_id)
    AND COALESCE(c.issue_id, a.issue_id) IN (SELECT id FROM closed_issue)
), picked AS (
  SELECT a.id
  FROM attachment a
  JOIN candidate ON candidate.id = a.id
  WHERE a.workspace_id = sqlc.arg(workspace_id)
  LIMIT sqlc.arg(batch_size)
  FOR UPDATE OF a SKIP LOCKED
)
DELETE FROM attachment
WHERE attachment.workspace_id = sqlc.arg(workspace_id)
  AND attachment.id IN (SELECT id FROM picked)
RETURNING attachment.url, attachment.size_bytes, attachment.issue_id, attachment.comment_id;

-- name: LockIssuesForRevisionBump :many
-- Storage cleanup bumps the revisions of the issues it removed attachments
-- from, after the delete committed and with no attachment lock held. Rows are
-- locked in id order so two such writers cannot deadlock each other.
SELECT id FROM issue
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(issue_ids)::uuid[])
ORDER BY id
FOR NO KEY UPDATE;

-- name: BumpIssueRevisions :many
UPDATE issue
SET revision = revision + 1
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(issue_ids)::uuid[])
RETURNING id, revision;

-- name: LockCommentsForRevisionBump :many
-- After the issues, in the issue -> comment order every owner-first path uses.
SELECT id FROM comment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(comment_ids)::uuid[])
ORDER BY id
FOR NO KEY UPDATE;

-- name: BumpCommentRevisions :many
UPDATE comment
SET revision = revision + 1
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(comment_ids)::uuid[])
RETURNING *;
