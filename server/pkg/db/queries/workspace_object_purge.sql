-- The workspace object purge ledger. Every deadline is a duration handed to
-- SQL so all replicas read Postgres's clock, as the channel media ledger does.

-- name: RecordWorkspaceObjectPurge :exec
-- Runs inside the workspace delete transaction, so the purge is recorded if
-- and only if the workspace rows are gone.
INSERT INTO workspace_object_purge (workspace_id)
VALUES (@workspace_id)
ON CONFLICT (workspace_id) DO NOTHING;

-- name: ClaimWorkspaceObjectPurge :one
-- Claims one workspace's purge for the pass that runs right after the delete
-- commits. A purge already leased by the worker, or not yet due, is left to
-- whoever holds it: no row comes back.
UPDATE workspace_object_purge
SET lease_token = @lease_token,
    lease_expires_at = now() + @lease::interval,
    attempts = attempts + 1
WHERE workspace_id = @workspace_id
  AND next_attempt_at <= now()
  AND (lease_expires_at IS NULL OR lease_expires_at <= now())
RETURNING *;

-- name: ClaimDueWorkspaceObjectPurge :one
-- Claims the next due purge for the worker. MATERIALIZED pins the single
-- candidate and SKIP LOCKED keeps replicas off each other's row; the object
-- deletes happen outside any transaction, gated by the lease token.
WITH due AS MATERIALIZED (
    SELECT candidate.workspace_id
    FROM workspace_object_purge candidate
    WHERE candidate.next_attempt_at <= now()
      AND (candidate.lease_expires_at IS NULL OR candidate.lease_expires_at <= now())
    ORDER BY candidate.next_attempt_at, candidate.workspace_id
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
UPDATE workspace_object_purge AS purge
SET lease_token = @lease_token,
    lease_expires_at = now() + @lease::interval,
    attempts = purge.attempts + 1
FROM due
WHERE purge.workspace_id = due.workspace_id
RETURNING purge.*;

-- name: AdvanceWorkspaceObjectPurge :execrows
-- A pass emptied the prefix. Keep the row for another pass after
-- redelete_delay: an upload that was already in flight when the workspace was
-- deleted can still land under the prefix after this pass listed it.
UPDATE workspace_object_purge
SET passes_done = passes_done + 1,
    lease_token = NULL,
    lease_expires_at = NULL,
    next_attempt_at = now() + @redelete_delay::interval,
    attempts = 0,
    last_error = NULL
WHERE workspace_id = @workspace_id
  AND lease_token = @lease_token;

-- name: ReleaseWorkspaceObjectPurge :execrows
-- A pass failed or ran out of time. Objects it already deleted stay deleted,
-- so the retry resumes on whatever is left.
UPDATE workspace_object_purge
SET lease_token = NULL,
    lease_expires_at = NULL,
    next_attempt_at = now() + @backoff::interval,
    last_error = @last_error
WHERE workspace_id = @workspace_id
  AND lease_token = @lease_token;

-- name: DeleteWorkspaceObjectPurge :execrows
-- The final pass succeeded.
DELETE FROM workspace_object_purge
WHERE workspace_id = @workspace_id
  AND lease_token = @lease_token;

-- name: ListExistingWorkspaceIDs :many
-- Which of ids still name a workspace. The orphaned-object cleanup command
-- uses it to tell a live workspace's prefix from a deleted one's.
SELECT id FROM workspace
WHERE id = ANY(@ids::uuid[]);
