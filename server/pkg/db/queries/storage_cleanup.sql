-- Storage cleanup (MUL-11338). An attachment qualifies when it was uploaded
-- before the cutoff to an issue that is done or closed, or to a comment on
-- one. It belongs to its comment's issue when it has a comment; one whose
-- issue_id names another issue, or that is also bound to a chat, never
-- qualifies, and a comment attachment without an issue_id qualifies through
-- its comment. Docs images, avatars, chat files and captured source-context
-- copies never qualify. The built-in done and cancelled keys qualify on their
-- own because a workspace's status catalog is seeded lazily.
--
-- ListStorageCleanupCandidates, DeleteStorageCleanupBatch and
-- CountStorageCleanupRemaining apply this same rule; keep them in step.

-- name: ListStorageCleanupCandidates :many
-- Everything that qualifies now, for a preview to pin and summarize.
SELECT a.id, a.size_bytes, a.created_at,
       COALESCE(c.issue_id, a.issue_id)::uuid AS owner_issue_id
FROM attachment a
LEFT JOIN comment c ON c.id = a.comment_id AND c.workspace_id = a.workspace_id
WHERE a.workspace_id = sqlc.arg(workspace_id)
  AND a.created_at < sqlc.arg(created_before)
  AND a.source_context_id IS NULL
  AND a.chat_session_id IS NULL
  AND a.chat_message_id IS NULL
  AND (a.comment_id IS NULL OR c.id IS NOT NULL)
  AND (a.issue_id IS NULL OR c.id IS NULL OR c.issue_id = a.issue_id)
  AND EXISTS (
    SELECT 1
    FROM issue i
    LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
    WHERE i.id = COALESCE(c.issue_id, a.issue_id)
      AND i.workspace_id = sqlc.arg(workspace_id)
      AND (i.status IN ('done', 'cancelled') OR s.category IN ('done', 'closed'))
  );

-- name: CreateStorageCleanupPreview :exec
INSERT INTO storage_cleanup_preview (workspace_id, id, created_by, created_at, attachment_ids)
VALUES (sqlc.arg(workspace_id), sqlc.arg(id), sqlc.arg(created_by), sqlc.arg(created_at), sqlc.arg(attachment_ids)::uuid[]);

-- name: DeleteExpiredStorageCleanupPreviews :exec
-- The table only ever holds the previews of the last day, so this scan is
-- small.
DELETE FROM storage_cleanup_preview
WHERE created_at < sqlc.arg(expired_before);

-- name: GetStorageCleanupPreviewTime :one
SELECT created_at FROM storage_cleanup_preview
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id);

-- name: DeleteStorageCleanupBatch :many
-- Deletes up to batch_size attachments of the preview's pinned set that were
-- uploaded before created_before and still qualify now: one whose issue was
-- reopened, or that moved to another owner, since the preview stays. Nothing
-- outside the pinned set is ever deleted.
--
-- It locks only attachment rows, never their issue or comment, and SKIP
-- LOCKED means it never waits on one either: a row another writer holds is
-- left for that writer, so this cannot close a lock cycle with the
-- owner-first paths. CountStorageCleanupRemaining reports what it skipped.
-- owner_issue_id is the issue the attachment belonged to, through its
-- comment when it named no issue itself.
WITH picked AS (
  SELECT a.id
  FROM attachment a
  LEFT JOIN comment c ON c.id = a.comment_id AND c.workspace_id = a.workspace_id
  WHERE a.workspace_id = sqlc.arg(workspace_id)
    AND a.id = ANY((
      SELECT p.attachment_ids FROM storage_cleanup_preview p
      WHERE p.workspace_id = sqlc.arg(workspace_id) AND p.id = sqlc.arg(preview_id)
    )::uuid[])
    AND a.created_at < sqlc.arg(created_before)
    AND a.source_context_id IS NULL
    AND a.chat_session_id IS NULL
    AND a.chat_message_id IS NULL
    AND (a.comment_id IS NULL OR c.id IS NOT NULL)
    AND (a.issue_id IS NULL OR c.id IS NULL OR c.issue_id = a.issue_id)
    AND EXISTS (
      SELECT 1
      FROM issue i
      LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
      WHERE i.id = COALESCE(c.issue_id, a.issue_id)
        AND i.workspace_id = sqlc.arg(workspace_id)
        AND (i.status IN ('done', 'cancelled') OR s.category IN ('done', 'closed'))
    )
  LIMIT sqlc.arg(batch_size)
  FOR UPDATE OF a SKIP LOCKED
)
DELETE FROM attachment
WHERE attachment.workspace_id = sqlc.arg(workspace_id)
  AND attachment.id IN (SELECT id FROM picked)
RETURNING attachment.url, attachment.size_bytes, attachment.comment_id,
  COALESCE(attachment.issue_id, (
    SELECT oc.issue_id FROM comment oc
    WHERE oc.id = attachment.comment_id AND oc.workspace_id = attachment.workspace_id
  ))::uuid AS owner_issue_id;

-- name: CountStorageCleanupRemaining :one
-- What DeleteStorageCleanupBatch would still delete for the same arguments.
SELECT COUNT(*)::bigint
FROM attachment a
LEFT JOIN comment c ON c.id = a.comment_id AND c.workspace_id = a.workspace_id
WHERE a.workspace_id = sqlc.arg(workspace_id)
  AND a.id = ANY((
    SELECT p.attachment_ids FROM storage_cleanup_preview p
    WHERE p.workspace_id = sqlc.arg(workspace_id) AND p.id = sqlc.arg(preview_id)
  )::uuid[])
  AND a.created_at < sqlc.arg(created_before)
  AND a.source_context_id IS NULL
  AND a.chat_session_id IS NULL
  AND a.chat_message_id IS NULL
  AND (a.comment_id IS NULL OR c.id IS NOT NULL)
  AND (a.issue_id IS NULL OR c.id IS NULL OR c.issue_id = a.issue_id)
  AND EXISTS (
    SELECT 1
    FROM issue i
    LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
    WHERE i.id = COALESCE(c.issue_id, a.issue_id)
      AND i.workspace_id = sqlc.arg(workspace_id)
      AND (i.status IN ('done', 'cancelled') OR s.category IN ('done', 'closed'))
  );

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
