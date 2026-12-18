-- name: GetSetting :one
SELECT * FROM secret_scan_setting WHERE workspace_id = $1;

-- name: EnsureSetting :one
INSERT INTO secret_scan_setting (workspace_id) VALUES ($1)
ON CONFLICT (workspace_id) DO UPDATE SET workspace_id = EXCLUDED.workspace_id
RETURNING *;

-- name: SetMode :one
INSERT INTO secret_scan_setting (workspace_id, mode) VALUES ($1, $2)
ON CONFLICT (workspace_id) DO UPDATE SET mode = EXCLUDED.mode, updated_at = now()
RETURNING *;

-- name: RecordFinding :execrows
-- A secret someone marked as not a secret stays dismissed; one that is back
-- in the text after being redacted or edited out is open again. Guarded by
-- comment.revision so an out-of-order callback from an older edit cannot
-- insert or reopen a finding after a newer revision cleaned or redacted it.
INSERT INTO secret_finding (
    workspace_id, issue_id, comment_id, author_type, author_id,
    rule, masked, fingerprint, status, resolved_at, comment_revision
)
SELECT
    sqlc.arg(workspace_id), sqlc.arg(issue_id), sqlc.arg(comment_id), sqlc.arg(author_type), sqlc.arg(author_id),
    sqlc.arg(rule), sqlc.arg(masked), sqlc.arg(fingerprint), sqlc.arg(status),
    CASE WHEN sqlc.arg(status)::text = 'open' THEN NULL ELSE now() END,
    sqlc.arg(comment_revision)::bigint
FROM comment c
WHERE c.id = sqlc.arg(comment_id)
  AND c.deleted_at IS NULL
  AND c.revision = sqlc.arg(comment_revision)::bigint
ON CONFLICT (comment_id, fingerprint) DO UPDATE SET
    status = EXCLUDED.status,
    resolved_by_type = NULL,
    resolved_by_id = NULL,
    resolved_at = EXCLUDED.resolved_at,
    comment_revision = EXCLUDED.comment_revision,
    updated_at = now()
WHERE secret_finding.comment_revision <= EXCLUDED.comment_revision
  AND secret_finding.status <> 'dismissed'
  AND (secret_finding.status <> EXCLUDED.status OR secret_finding.comment_revision < EXCLUDED.comment_revision);

-- name: ResolveMissingFindings :execrows
-- Open findings whose secret an edit took out of the comment. Guarded by
-- comment.revision so a delayed callback from an earlier clean edit cannot
-- close findings recorded by a newer revision.
UPDATE secret_finding f SET
    status = 'resolved',
    resolved_at = now(),
    comment_revision = sqlc.arg(comment_revision)::bigint,
    updated_at = now()
FROM comment c
WHERE f.comment_id = sqlc.arg(comment_id)
  AND c.id = f.comment_id
  AND c.deleted_at IS NULL
  AND c.revision = sqlc.arg(comment_revision)::bigint
  AND f.comment_revision <= sqlc.arg(comment_revision)::bigint
  AND f.status = 'open'
  AND NOT (f.fingerprint = ANY(sqlc.arg(keep)::text[]));

-- name: ListFindingFingerprints :many
-- Pages visible secret groups by (latest created_at, fingerprint) so every
-- returned group is complete and never split across pages.
SELECT f.fingerprint, max(f.created_at)::timestamptz AS latest_at
FROM secret_finding f
JOIN comment c ON c.id = f.comment_id AND c.deleted_at IS NULL
JOIN issue i ON i.id = f.issue_id
WHERE f.workspace_id = sqlc.arg(workspace_id) AND f.status = sqlc.arg(status)
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL
       OR NOT COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[]))
GROUP BY f.fingerprint
HAVING (
    sqlc.narg('cursor_at')::timestamptz IS NULL
    OR max(f.created_at) < sqlc.narg('cursor_at')::timestamptz
    OR (max(f.created_at) = sqlc.narg('cursor_at')::timestamptz AND f.fingerprint < sqlc.narg('cursor_fingerprint')::text)
)
ORDER BY max(f.created_at) DESC, f.fingerprint DESC
LIMIT sqlc.arg(page_limit);

-- name: ListFindingsByFingerprints :many
SELECT sqlc.embed(f), i.number AS issue_number, i.title AS issue_title
FROM secret_finding f
JOIN comment c ON c.id = f.comment_id AND c.deleted_at IS NULL
JOIN issue i ON i.id = f.issue_id
WHERE f.workspace_id = sqlc.arg(workspace_id)
  AND f.status = sqlc.arg(status)
  AND f.fingerprint = ANY(sqlc.arg(fingerprints)::text[])
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL
       OR NOT COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[]))
ORDER BY f.created_at DESC, f.id DESC;

-- name: CountFindings :many
-- Counts secrets, not comments: one pasted into three comments, even across
-- projects, is one row in the list.
SELECT f.status, count(DISTINCT f.fingerprint)::bigint AS total
FROM secret_finding f
JOIN comment c ON c.id = f.comment_id AND c.deleted_at IS NULL
JOIN issue i ON i.id = f.issue_id
WHERE f.workspace_id = sqlc.arg(workspace_id)
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL
       OR NOT COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[]))
GROUP BY f.status;

-- name: ListOpenIssueFindings :many
SELECT f.*
FROM secret_finding f
JOIN comment c ON c.id = f.comment_id AND c.deleted_at IS NULL
WHERE f.workspace_id = $1 AND f.issue_id = $2 AND f.status = 'open'
ORDER BY f.created_at;

-- name: ListIssueRedactions :many
-- Latest redaction per live comment on an issue, so the comment header can
-- show who redacted it (or that it was redacted automatically) once the open
-- notice is gone.
SELECT DISTINCT ON (f.comment_id)
    f.comment_id, f.resolved_by_type, f.resolved_by_id, f.resolved_at
FROM secret_finding f
JOIN comment c ON c.id = f.comment_id AND c.deleted_at IS NULL
WHERE f.workspace_id = $1 AND f.issue_id = $2 AND f.status = 'redacted'
ORDER BY f.comment_id, f.resolved_at DESC NULLS LAST, f.updated_at DESC;

-- name: GetFindings :many
SELECT f.*, i.project_id
FROM secret_finding f
JOIN issue i ON i.id = f.issue_id
WHERE f.workspace_id = $1 AND f.id = ANY(sqlc.arg(ids)::uuid[]);

-- name: ListOpenCommentFingerprints :many
SELECT fingerprint
FROM secret_finding
WHERE comment_id = $1 AND status = 'open';

-- name: DismissFindings :many
UPDATE secret_finding f SET
    status = 'dismissed',
    resolved_by_type = sqlc.arg(resolved_by_type),
    resolved_by_id = sqlc.arg(resolved_by_id),
    resolved_at = now(),
    updated_at = now()
FROM comment c
WHERE f.workspace_id = sqlc.arg(workspace_id)
  AND f.id = ANY(sqlc.arg(ids)::uuid[])
  AND f.status = 'open'
  AND c.id = f.comment_id
  AND c.deleted_at IS NULL
RETURNING f.id, f.issue_id;

-- name: SettleCommentFindings :many
-- Atomically settles open findings for one comment only if the comment has not
-- moved past expected_revision and no finding belongs to a newer revision.
-- Prevents a stale manual redact from closing findings from a concurrent edit.
UPDATE secret_finding f SET
    status = sqlc.arg(status),
    resolved_by_type = sqlc.arg(resolved_by_type),
    resolved_by_id = sqlc.arg(resolved_by_id),
    resolved_at = now(),
    comment_revision = sqlc.arg(expected_revision)::bigint,
    updated_at = now()
FROM comment c
WHERE f.workspace_id = sqlc.arg(workspace_id)
  AND f.comment_id = sqlc.arg(comment_id)
  AND f.id = ANY(sqlc.arg(ids)::uuid[])
  AND f.status = 'open'
  AND c.id = f.comment_id
  AND c.deleted_at IS NULL
  AND c.revision = sqlc.arg(expected_revision)::bigint
  AND f.comment_revision <= sqlc.arg(expected_revision)::bigint
RETURNING f.id, f.issue_id;

-- name: CountOpenFindingsByIDs :one
SELECT count(*)::bigint
FROM secret_finding
WHERE workspace_id = $1
  AND id = ANY(sqlc.arg(ids)::uuid[])
  AND status = 'open';

-- name: DeleteCommentFindings :exec
DELETE FROM secret_finding WHERE comment_id = ANY(sqlc.arg(comment_ids)::uuid[]);

-- name: DeleteIssueFindings :exec
DELETE FROM secret_finding WHERE issue_id = $1;

-- name: ListCommentInboxBodies :many
SELECT id, body FROM inbox_item
WHERE issue_id = sqlc.arg(issue_id)
  AND details->>'comment_id' = sqlc.arg(comment_id)::text
  AND body IS NOT NULL;

-- name: SetInboxBody :exec
UPDATE inbox_item SET body = $2 WHERE id = $1;
