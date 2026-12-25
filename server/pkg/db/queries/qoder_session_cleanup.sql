-- Qoder Cloud Agents session cleanup outbox.
--
-- Deleting a chat or issue writes one row per distinct session id in the same
-- transaction that removes the mapping; the Qoder supervisor archives it later.
-- Nothing here calls Qoder: the delete request must not depend on a remote API.

-- name: EnqueueQoderSessionCleanup :exec
-- ON CONFLICT covers the partial unique index over pending/in_progress/done,
-- so a session already queued or already archived by this workspace is not
-- requested twice. Failed and skipped rows do not block a later attempt.
INSERT INTO qoder_session_cleanup (workspace_id, session_id, reason, next_attempt_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT DO NOTHING;

-- name: ListQoderSessionIDsByChatSession :many
-- Every historical run of the chat, not only the active ones: completed and
-- cancelled tasks keep their session_id, and the chat delete clears
-- chat_session_id, so this must run before it. Only Qoder runs: session_id is
-- provider-specific, and other runtimes must never be queued. Only managed
-- connections: the server holds no Qoder credentials for a standalone bridge.
SELECT DISTINCT t.session_id::text AS session_id
FROM agent_task_queue t
JOIN agent_runtime rt ON rt.id = t.runtime_id AND rt.provider = 'qoder_cloud'
JOIN cloud_agent_connection c ON c.workspace_id = rt.workspace_id AND c.provider = rt.provider
WHERE t.chat_session_id = $1
  AND t.session_id IS NOT NULL
  AND t.session_id <> ''
ORDER BY t.session_id;

-- name: ListQoderSessionIDsByIssue :many
-- Must run before the issue delete removes its tasks. Only Qoder runs of a
-- managed connection; see ListQoderSessionIDsByChatSession.
SELECT DISTINCT t.session_id::text AS session_id
FROM agent_task_queue t
JOIN agent_runtime rt ON rt.id = t.runtime_id AND rt.provider = 'qoder_cloud'
JOIN cloud_agent_connection c ON c.workspace_id = rt.workspace_id AND c.provider = rt.provider
WHERE t.issue_id = $1
  AND t.session_id IS NOT NULL
  AND t.session_id <> ''
ORDER BY t.session_id;

-- name: QoderSessionHasActiveTask :one
-- A session still referenced by a live task must not be archived; the row is
-- retried later. The prefix is what idx_agent_task_queue_active_session holds;
-- the full comparison decides.
SELECT EXISTS (
    SELECT 1
    FROM agent_task_queue
    WHERE left(session_id, 256) = left($1::text, 256)
      AND session_id = $1::text
      AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
);

-- name: ReclaimStaleQoderSessionCleanup :execrows
-- A process that claimed a row and died leaves it in_progress; put it back.
UPDATE qoder_session_cleanup
SET status = 'pending', next_attempt_at = now(), updated_at = now()
WHERE status = 'in_progress'
  AND updated_at < now() - interval '15 minutes';

-- name: ClaimQoderSessionCleanup :many
-- FOR UPDATE SKIP LOCKED keeps one row for one worker on every replica. The
-- supervisor already holds a database advisory lock, but the claim stays safe
-- on its own.
WITH due AS (
    SELECT id
    FROM qoder_session_cleanup
    WHERE status = 'pending'
      AND next_attempt_at <= now()
    ORDER BY next_attempt_at, id
    FOR UPDATE SKIP LOCKED
    LIMIT $1
)
UPDATE qoder_session_cleanup q
SET status = 'in_progress', attempts = q.attempts + 1, updated_at = now()
FROM due
WHERE q.id = due.id
RETURNING q.id, q.workspace_id, q.session_id, q.reason, q.attempts;

-- name: CompleteQoderSessionCleanup :exec
UPDATE qoder_session_cleanup
SET status = 'done', last_error_code = '', completed_at = now(), updated_at = now()
WHERE id = $1;

-- name: RetryQoderSessionCleanup :exec
UPDATE qoder_session_cleanup
SET status = 'pending', next_attempt_at = $2, last_error_code = $3, updated_at = now()
WHERE id = $1;

-- name: ResumeQoderSessionCleanup :exec
-- Saving the connection may bring working credentials, so cleanups waiting for
-- them are due now, with a fresh retry allowance.
UPDATE qoder_session_cleanup
SET next_attempt_at = now(), attempts = 0, updated_at = now()
WHERE workspace_id = $1
  AND status = 'pending'
  AND last_error_code IN ('needs_reauth', 'connection_missing');

-- name: FailQoderSessionCleanup :exec
UPDATE qoder_session_cleanup
SET status = 'failed', last_error_code = $2, completed_at = now(), updated_at = now()
WHERE id = $1;

-- name: SkipQoderSessionCleanup :exec
UPDATE qoder_session_cleanup
SET status = 'skipped', last_error_code = $2, completed_at = now(), updated_at = now()
WHERE id = $1;
