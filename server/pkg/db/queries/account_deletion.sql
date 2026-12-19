-- Self-service account deletion (MUL-10578). The deletion request commits the
-- account tombstone and one account_deletion row; the cleanup job then claims
-- running rows and works through their remaining steps.

-- name: CreateAccountDeletion :one
INSERT INTO account_deletion (user_id, requested_via, report)
VALUES ($1, $2, $3)
RETURNING *;

-- name: GetAccountDeletionByUser :one
SELECT * FROM account_deletion
WHERE user_id = $1;

-- name: ClaimAccountDeletion :one
-- Claims the longest-due running deletion by pushing next_attempt_at past the
-- lease, so no other runner picks it up while this one works on it. A runner
-- that dies loses the claim when the lease runs out.
UPDATE account_deletion SET
    attempts = attempts + 1,
    next_attempt_at = now() + make_interval(secs => sqlc.arg(lease_seconds)::double precision),
    updated_at = now()
WHERE id = (
    SELECT d.id FROM account_deletion AS d
    WHERE d.status = 'running'
      AND d.next_attempt_at <= now()
    ORDER BY d.next_attempt_at
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: ClaimAccountDeletionByID :one
-- ClaimAccountDeletion for one deletion, found by its primary key. A separate
-- query because an optional id filter cannot use the key under a generic plan
-- and walks the whole due queue instead.
UPDATE account_deletion SET
    attempts = attempts + 1,
    next_attempt_at = now() + make_interval(secs => sqlc.arg(lease_seconds)::double precision),
    updated_at = now()
WHERE id = (
    SELECT d.id FROM account_deletion AS d
    WHERE d.id = sqlc.arg(id)
      AND d.status = 'running'
      AND d.next_attempt_at <= now()
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: AdvanceAccountDeletion :exec
-- Records a finished step. The claim stays in place.
UPDATE account_deletion SET
    step = sqlc.arg(step),
    report = sqlc.arg(report),
    last_error = NULL,
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND status = 'running';

-- name: RetryAccountDeletion :exec
-- Releases a failed claim so a later run retries from the recorded step.
UPDATE account_deletion SET
    last_error = sqlc.arg(last_error),
    report = sqlc.arg(report),
    next_attempt_at = now() + make_interval(secs => sqlc.arg(retry_seconds)::double precision),
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND status = 'running';

-- name: ParkAccountDeletion :exec
-- Everything but some workspaces is done: keeps the deletion open, back at
-- the given step after the wait, with the claim released.
UPDATE account_deletion SET
    step = sqlc.arg(step),
    report = sqlc.arg(report),
    last_error = sqlc.arg(last_error),
    next_attempt_at = now() + make_interval(secs => sqlc.arg(retry_seconds)::double precision),
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND status = 'running';

-- name: CompleteAccountDeletion :exec
UPDATE account_deletion SET
    status = 'completed',
    step = 'done',
    report = sqlc.arg(report),
    last_error = NULL,
    completed_at = now(),
    updated_at = now()
WHERE id = sqlc.arg(id)
  AND status = 'running';

-- name: ListAccountDeletionWorkspaces :many
-- Every workspace the account belongs to, whatever the role, with the counts
-- the deletion checks need. member_count includes the account itself.
SELECT
    m.id AS member_id,
    m.role,
    w.id AS workspace_id,
    w.name AS workspace_name,
    w.slug AS workspace_slug,
    (SELECT count(*) FROM member AS m2 WHERE m2.workspace_id = m.workspace_id)::bigint AS member_count,
    (SELECT count(*) FROM member AS m3 WHERE m3.workspace_id = m.workspace_id AND m3.role = 'owner')::bigint AS owner_count
FROM member AS m
JOIN workspace AS w ON w.id = m.workspace_id
WHERE m.user_id = $1
ORDER BY w.created_at ASC, w.id ASC;

-- name: CountWorkspaceMembers :one
SELECT count(*)::bigint FROM member
WHERE workspace_id = $1;

-- name: ListOwnerSuccessorCandidates :many
-- Who takes over a workspace whose only owner deleted their account while
-- other members remained: the earliest admin, otherwise the earliest member.
-- Guests are never promoted.
SELECT * FROM member
WHERE workspace_id = sqlc.arg(workspace_id)
  AND user_id <> sqlc.arg(user_id)
  AND role IN ('admin', 'member')
ORDER BY CASE role WHEN 'admin' THEN 0 ELSE 1 END, created_at ASC, id ASC;

-- name: DeletePersonalAccessTokensByUser :many
DELETE FROM personal_access_token
WHERE user_id = $1
RETURNING token_hash;

-- name: DeleteMCPOAuthDataByUser :exec
WITH
    deleted_codes AS (
        DELETE FROM mcp_oauth_auth_code
        WHERE mcp_oauth_auth_code.user_id = $1
    ),
    deleted_tokens AS (
        DELETE FROM mcp_oauth_token
        WHERE mcp_oauth_token.user_id = $1
    )
DELETE FROM mcp_oauth_grant
WHERE mcp_oauth_grant.user_id = $1;

-- name: DeleteMCPCallLogsByUser :exec
DELETE FROM mcp_call_log
WHERE user_id = $1;

-- name: DeleteTaskTokensByUser :exec
DELETE FROM task_token
WHERE user_id = $1;

-- name: DeleteDaemonTokensByOwner :many
DELETE FROM daemon_token
WHERE owner_id = $1
RETURNING token_hash;

-- name: StopCloudAgentConnectionsByOwner :many
-- The connection's token is a daemon token of the same owner, deleted with
-- them; this stops the connection itself. The row and its journal are removed
-- by the cleanup job once remote work has been cancelled.
UPDATE cloud_agent_connection SET
    enabled = false,
    status = 'stopped',
    last_error = '',
    revision = revision + 1
WHERE owner_id = $1
RETURNING workspace_id;

-- name: ListCloudAgentConnectionWorkspacesByOwner :many
SELECT workspace_id FROM cloud_agent_connection
WHERE owner_id = $1;

-- name: DeleteDrainedCloudAgentConnectionsByOwner :execrows
DELETE FROM cloud_agent_connection
WHERE owner_id = $1
  AND journal_encrypted = '';

-- name: ListAccountDeletionChatSessions :many
-- Every chat the account started, in every workspace and state.
SELECT * FROM chat_session
WHERE creator_id = $1
ORDER BY created_at ASC, id ASC;

-- name: DeleteChatAttachmentsBySession :many
-- Files attached in a chat, returned so their stored objects can be removed
-- once the deletion commits.
DELETE FROM attachment
WHERE chat_session_id = $1
RETURNING url;

-- name: DeletePersonalDataByUser :exec
-- Rows that only ever belonged to the account, in every workspace it ever
-- joined: leaving a workspace keeps pins, unread markers and preferences, so
-- the current memberships do not find them all, so every table is matched by
-- user alone, each through an index that leads with the user (MUL-10631).
-- cancelled_by_name is matched through idx_agent_task_queue_cancelled_by.
WITH pins AS (
    DELETE FROM pinned_item AS p WHERE p.user_id = $1
),
unread AS (
    DELETE FROM issue_unread AS u WHERE u.user_id = $1
),
notification_prefs AS (
    DELETE FROM notification_preference AS n WHERE n.user_id = $1
),
runtime_prefs AS (
    DELETE FROM user_runtime_preference AS urp WHERE urp.user_id = $1
),
search_access AS (
    DELETE FROM member_search_access AS msa WHERE msa.user_id = $1
),
plugin_storage_rows AS (
    DELETE FROM plugin_storage AS ps WHERE ps.scope_type = 'user' AND ps.scope_id = $1
),
inbox AS (
    DELETE FROM inbox_item WHERE recipient_type = 'member' AND recipient_id = $1
),
pinned_agents AS (
    DELETE FROM chat_pinned_agent WHERE user_id = $1
),
remote_apps AS (
    DELETE FROM remote_app_connection WHERE scope = 'personal' AND owner_id = $1
),
lark_apps AS (
    DELETE FROM lark_app_connection WHERE scope = 'personal' AND owner_id = $1
),
composio AS (
    DELETE FROM user_composio_connection WHERE user_id = $1
),
client_usage AS (
    DELETE FROM client_usage_daily WHERE user_id = $1
),
private_doc_ids AS (
    SELECT id FROM doc WHERE owner_id = $1 AND visibility = 'private'
),
private_doc_versions AS (
    DELETE FROM doc_version WHERE doc_id IN (SELECT id FROM private_doc_ids)
),
private_doc_comments AS (
    DELETE FROM doc_comment WHERE doc_id IN (SELECT id FROM private_doc_ids)
),
private_doc_collab AS (
    DELETE FROM doc_collab_state WHERE doc_id IN (SELECT id FROM private_doc_ids)
),
private_doc_revisions AS (
    DELETE FROM doc_revision WHERE doc_id IN (SELECT id FROM private_doc_ids)
),
private_doc_folders AS (
    DELETE FROM doc_folder WHERE owner_id = $1 AND visibility = 'private'
),
private_docs AS (
    DELETE FROM doc WHERE owner_id = $1 AND visibility = 'private'
)
UPDATE agent_task_queue SET cancelled_by_name = NULL
WHERE cancelled_by_id = $1
  AND cancelled_by_name IS NOT NULL;

-- name: ListPendingInvitationsForInvitee :many
-- Read in the deletion request itself: the address is not kept anywhere after
-- it commits, so invitations sent to it are revoked there.
SELECT id, workspace_id, invitee_user_id FROM workspace_invitation
WHERE status = 'pending'
  AND (invitee_user_id = sqlc.arg(user_id) OR invitee_email = sqlc.arg(email)::text)
ORDER BY created_at ASC;

-- name: DeleteChatAppBindingsByUser :exec
-- Chat app identities linked to the account, in every workspace. Removed in
-- the deletion request itself so a linked chat identity cannot keep acting
-- as the account until the cleanup reaches its workspaces.
WITH lark AS (
    DELETE FROM lark_user_binding AS lb WHERE lb.multica_user_id = sqlc.arg(user_id)::uuid
)
DELETE FROM channel_user_binding AS cb WHERE cb.multica_user_id = sqlc.arg(user_id)::uuid;

-- name: DeleteAccountAvatarAttachment :execrows
-- The upload behind an avatar: an attachment the account uploaded and never
-- bound to anything. A bound one is content and stays.
DELETE FROM attachment
WHERE id = sqlc.arg(id)
  AND uploader_type = 'member'
  AND uploader_id = sqlc.arg(user_id)
  AND issue_id IS NULL
  AND comment_id IS NULL
  AND chat_session_id IS NULL
  AND chat_message_id IS NULL
  AND task_id IS NULL
  AND source_context_id IS NULL;

-- name: AppendAccountDeletionPendingObjects :exec
-- Records stored objects whose rows the cleanup is about to delete, in the
-- same transaction, so a failed or interrupted object delete is retried from
-- here rather than lost with the rows.
UPDATE account_deletion SET
    pending_object_keys = pending_object_keys || sqlc.arg(keys)::text[],
    updated_at = now()
WHERE id = sqlc.arg(id);

-- name: GetAccountDeletionPendingObjects :one
SELECT pending_object_keys FROM account_deletion
WHERE id = $1;

-- name: RemoveAccountDeletionPendingObjects :exec
-- Drops keys storage has confirmed deleted. Keys appended meanwhile stay.
UPDATE account_deletion SET
    pending_object_keys = ARRAY(
        SELECT k FROM unnest(pending_object_keys) AS k
        WHERE k <> ALL (sqlc.arg(keys)::text[])
    ),
    updated_at = now()
WHERE id = sqlc.arg(id);

-- name: ListPendingInvitationsIntoWorkspace :many
-- Invitations still open into a workspace about to be deleted with the
-- account that owns it alone; revoked with the deletion so nobody joins it.
SELECT id, workspace_id, invitee_user_id FROM workspace_invitation
WHERE workspace_id = $1
  AND status = 'pending'
ORDER BY created_at ASC;

-- name: MarkWorkspaceDeletionPending :exec
-- Run under the workspace row lock, once the members are counted: from here
-- on CreateMember adds nobody to it.
UPDATE workspace SET deletion_pending_at = COALESCE(deletion_pending_at, now())
WHERE id = $1;
