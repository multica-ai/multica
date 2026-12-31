-- Two-step verification for runs on a machine (MUL-12583). See
-- server/internal/service/run_verification.go for the rules.
--
-- A machine is (owner_id, target_id) in two_factor_policy: target_id is the
-- daemon_id its runtimes carry, or the runtime id for one without a daemon_id.
--
-- What a run waits for or was given lives in its context:
--   two_factor_hold     when it started waiting. The run is 'deferred' with no
--                       fire_at, so nothing promotes it.
--   two_factor_release  {task_id, grant_id, at}. task_id is there because a
--                       retry copies its parent's context.
--   two_factor_requested  {task_id, user_id}: that person asked for the run, so
--                       what its agent hands on is theirs too.

-- name: GetMachineForRuntime :one
SELECT r.owner_id, COALESCE(NULLIF(r.daemon_id, ''), r.id::text)::text AS target_id
FROM agent_runtime r
WHERE r.id = @runtime_id AND r.owner_id IS NOT NULL;

-- name: GetMachinePolicyForRuntime :one
SELECT p.* FROM agent_runtime r
JOIN two_factor_policy p ON p.target_type = 'machine' AND p.owner_id = r.owner_id
 AND p.target_id = COALESCE(NULLIF(r.daemon_id, ''), r.id::text)
WHERE r.id = @runtime_id;

-- name: IsAnyRuntimeProtected :one
SELECT EXISTS (
    SELECT 1 FROM agent_runtime r
    JOIN two_factor_policy p ON p.target_type = 'machine' AND p.owner_id = r.owner_id
     AND p.target_id = COALESCE(NULLIF(r.daemon_id, ''), r.id::text)
    WHERE r.id = ANY(@runtime_ids::uuid[])
)::bool AS protected;

-- name: ListRuntimeIDsForProfile :many
-- Runtimes on the machines a custom runtime profile applies to: the one it is
-- bound to, the ones that registered it, and the one it is about to be bound
-- to.
SELECT r.id FROM agent_runtime r
LEFT JOIN runtime_profile p ON p.id = sqlc.narg(profile_id)::uuid AND p.workspace_id = r.workspace_id
WHERE r.workspace_id = @workspace_id
  AND (r.profile_id = sqlc.narg(profile_id)::uuid OR r.daemon_id = p.daemon_id OR r.daemon_id = sqlc.narg(daemon_id)::text);

-- name: ListRuntimeIDsForMcpServer :many
-- Runtimes of the agents a workspace MCP server is assigned to.
SELECT DISTINCT a.runtime_id::uuid AS runtime_id
FROM agent_mcp_server ams
JOIN workspace_mcp_server s ON s.id = ams.server_id
JOIN agent a ON a.id = ams.agent_id
WHERE ams.server_id = @server_id AND s.workspace_id = @workspace_id
  AND a.archived_at IS NULL AND a.runtime_id IS NOT NULL;

-- name: ListMachinePoliciesForWorkspace :many
-- Every runtime in the workspace whose machine is protected.
SELECT r.id AS runtime_id, p.owner_id, p.target_id, p.window_seconds
FROM agent_runtime r
JOIN two_factor_policy p ON p.target_type = 'machine' AND p.owner_id = r.owner_id
 AND p.target_id = COALESCE(NULLIF(r.daemon_id, ''), r.id::text)
WHERE r.workspace_id = @workspace_id
ORDER BY r.id;

-- name: SetMachinePolicy :one
-- Writes the policy and its history row together.
WITH policy AS (
    INSERT INTO two_factor_policy (target_type, owner_id, target_id, window_seconds)
    VALUES ('machine', @owner_id, @target_id, @window_seconds)
    ON CONFLICT (target_type, owner_id, target_id) DO UPDATE
    SET window_seconds = EXCLUDED.window_seconds, updated_at = now()
    RETURNING *
), history AS (
    INSERT INTO two_factor_policy_change (target_type, owner_id, target_id, window_seconds, changed_by)
    SELECT policy.target_type, policy.owner_id, policy.target_id, policy.window_seconds, sqlc.arg(changed_by)::uuid FROM policy
)
SELECT * FROM policy;

-- name: DeleteMachinePolicy :execrows
-- Also ends every verification given for the machine, whoever gave it, so
-- protecting it again starts over. Expired ones too: a run they released may
-- still be waiting to start.
WITH gone AS (
    DELETE FROM two_factor_policy
    WHERE two_factor_policy.target_type = 'machine' AND two_factor_policy.owner_id = @owner_id
      AND two_factor_policy.target_id = @target_id
    RETURNING *
), ended AS (
    UPDATE two_factor_grant SET revoked_at = now()
    FROM gone
    WHERE two_factor_grant.target_type = gone.target_type AND two_factor_grant.owner_id = gone.owner_id
      AND two_factor_grant.target_id = gone.target_id AND two_factor_grant.revoked_at IS NULL
)
INSERT INTO two_factor_policy_change (target_type, owner_id, target_id, window_seconds, changed_by)
SELECT gone.target_type, gone.owner_id, gone.target_id, NULL, sqlc.arg(changed_by)::uuid FROM gone;

-- name: CopyMachinePolicy :exec
-- A daemon that re-registers under a new id is the same machine. The shorter
-- window wins when both ids are already protected.
WITH copied AS (
    INSERT INTO two_factor_policy (target_type, owner_id, target_id, window_seconds)
    SELECT p.target_type, p.owner_id, sqlc.arg(new_target_id)::text, p.window_seconds
    FROM two_factor_policy p
    WHERE p.target_type = 'machine' AND p.owner_id = @owner_id AND p.target_id = @old_target_id
    ON CONFLICT (target_type, owner_id, target_id) DO UPDATE
    SET window_seconds = LEAST(two_factor_policy.window_seconds, EXCLUDED.window_seconds), updated_at = now()
    WHERE EXCLUDED.window_seconds < two_factor_policy.window_seconds
    RETURNING *
)
INSERT INTO two_factor_policy_change (target_type, owner_id, target_id, window_seconds, changed_by)
SELECT copied.target_type, copied.owner_id, copied.target_id, copied.window_seconds, copied.owner_id FROM copied;

-- name: CreateMachineGrant :one
-- No row when the account left the two-step verification period its proof was
-- checked in, or when the machine is no longer protected.
INSERT INTO two_factor_grant (user_id, period_id, target_type, owner_id, target_id, method, expires_at)
SELECT u.user_id, u.period_id, p.target_type, p.owner_id, p.target_id, @method,
       now() + make_interval(secs => p.window_seconds)
FROM two_factor_policy p
JOIN user_two_factor u ON u.user_id = @user_id AND u.period_id = @period_id
WHERE p.target_type = 'machine' AND p.owner_id = @owner_id AND p.target_id = @target_id
RETURNING *;

-- name: ListActiveMachineGrants :many
-- The user's grants that still cover a new run, newest first. Shortening the
-- window shortens grants already given; lengthening it does not extend them.
SELECT g.id, g.owner_id, g.target_id,
       LEAST(g.expires_at, g.created_at + make_interval(secs => p.window_seconds))::timestamptz AS valid_until
FROM two_factor_grant g
JOIN user_two_factor u ON u.user_id = g.user_id AND u.period_id = g.period_id
JOIN two_factor_policy p ON p.target_type = g.target_type AND p.owner_id = g.owner_id AND p.target_id = g.target_id
WHERE g.user_id = @user_id AND g.target_type = 'machine'
  AND (sqlc.narg(owner_id)::uuid IS NULL OR g.owner_id = sqlc.narg(owner_id)::uuid)
  AND (sqlc.narg(target_id)::text IS NULL OR g.target_id = sqlc.narg(target_id)::text)
  AND g.revoked_at IS NULL AND g.expires_at > now()
  AND g.created_at + make_interval(secs => p.window_seconds) > now()
ORDER BY g.created_at DESC;

-- name: RevokeMachineGrants :execrows
UPDATE two_factor_grant SET revoked_at = now()
WHERE user_id = @user_id AND target_type = 'machine' AND owner_id = @owner_id AND target_id = @target_id
  AND revoked_at IS NULL AND expires_at > now();

-- name: GetTaskVerification :one
-- What two-step verification says about one run. No row when its machine is
-- not protected. 'released' holds after the grant expires, so a run waiting
-- behind others is not asked for twice, but not after the grant is revoked,
-- after the account's two-step verification was turned off or reset, or once
-- the release is a day old. An automatic retry inherits its parent's release
-- if the grant was still valid when the retry was created. As for a new run,
-- shortening the window shortens the grant.
SELECT p.owner_id, p.target_id, t.originator_user_id, t.status,
       COALESCE(t.context->>'two_factor_release', '')::text AS release_marker,
       EXISTS (
           SELECT 1 FROM two_factor_grant g
           JOIN user_two_factor u ON u.user_id = g.user_id AND u.period_id = g.period_id
           WHERE g.id::text = t.context->'two_factor_release'->>'grant_id'
             AND g.user_id = t.originator_user_id
             AND g.target_type = p.target_type AND g.owner_id = p.owner_id AND g.target_id = p.target_id
             AND g.revoked_at IS NULL
             AND (t.context->'two_factor_release'->>'at')::timestamptz > now() - interval '24 hours'
             AND (
                 t.context->'two_factor_release'->>'task_id' = t.id::text
                 OR (t.retry_of_task_id IS NOT NULL
                     AND LEAST(g.expires_at, g.created_at + make_interval(secs => p.window_seconds)) > t.created_at)
             )
       )::bool AS released
FROM agent_task_queue t
JOIN agent_runtime r ON r.id = t.runtime_id
JOIN two_factor_policy p ON p.target_type = 'machine' AND p.owner_id = r.owner_id
 AND p.target_id = COALESCE(NULLIF(r.daemon_id, ''), r.id::text)
WHERE t.id = @task_id;

-- name: MarkRunRequested :exec
-- Records that the person a run acts for asked for it.
UPDATE agent_task_queue
SET context = COALESCE(context, '{}'::jsonb) || jsonb_build_object('two_factor_requested',
        jsonb_build_object('task_id', id, 'user_id', originator_user_id))
WHERE id = @task_id AND originator_user_id = sqlc.arg(user_id)::uuid;

-- name: RunWasRequestedBy :one
-- Whether the person asked for this run, as MarkRunRequested or a release
-- recorded it. originator_source does not say so: runs that a wakeup or an
-- autopilot started can carry 'direct_human' too. An automatic retry is the
-- run it repeats; any other copy of the context counts for nothing.
SELECT EXISTS (
    SELECT 1 FROM agent_task_queue t
    WHERE t.id = @task_id AND t.originator_user_id = sqlc.arg(user_id)::uuid
      AND t.context->'two_factor_requested'->>'user_id' = t.originator_user_id::text
      AND t.context->'two_factor_requested'->>'task_id' IN (t.id::text, t.retry_of_task_id::text)
)::bool AS requested;

-- name: HoldQueuedTaskForVerification :one
-- Parks a run that was just queued. No row when a daemon claimed it first (the
-- claim gate decides then) or when a release arrived in between.
UPDATE agent_task_queue
SET status = 'deferred', fire_at = NULL,
    context = (COALESCE(context, '{}'::jsonb) - 'channel_issue_media_pending' - 'two_factor_release')
              || jsonb_build_object('two_factor_hold', now())
WHERE id = @id AND status = 'queued'
  AND COALESCE(context->>'two_factor_release', '') = @release_marker::text
RETURNING *;

-- name: HoldClaimedTaskForVerification :one
-- Parks a run a daemon claimed but was not given yet, like
-- RequeueAgentTaskAfterClaimFailure. dispatched_at names the claim.
UPDATE agent_task_queue
SET status = 'deferred', fire_at = NULL,
    dispatched_at = NULL, first_dispatched_at = NULL, prepare_lease_expires_at = NULL,
    delivered_comment_ids = '{}',
    context = (COALESCE(context, '{}'::jsonb) - 'channel_issue_media_pending' - 'two_factor_release')
              || jsonb_build_object('two_factor_hold', now())
WHERE id = @id AND status = 'dispatched' AND started_at IS NULL AND dispatched_at = @dispatched_at
  AND COALESCE(context->>'two_factor_release', '') = @release_marker::text
RETURNING *;

-- name: ReleaseTasksWithGrant :many
-- Records the grant on this person's runs that wait to start on its machine,
-- and that they asked for them.
-- A held one becomes due; one that is not held keeps its schedule.
UPDATE agent_task_queue t
SET context = (COALESCE(t.context, '{}'::jsonb) - 'two_factor_hold') || jsonb_build_object('two_factor_release',
        jsonb_build_object('task_id', t.id, 'grant_id', g.id, 'at', now()),
        'two_factor_requested', jsonb_build_object('task_id', t.id, 'user_id', g.user_id)),
    fire_at = CASE WHEN t.context->>'two_factor_hold' IS NOT NULL THEN now() ELSE t.fire_at END
FROM two_factor_grant g, agent_runtime r
WHERE t.id = ANY(@task_ids::uuid[])
  AND g.id = @grant_id AND g.revoked_at IS NULL AND g.expires_at > now()
  AND t.originator_user_id = g.user_id
  AND t.status IN ('queued', 'deferred', 'dispatched')
  -- Expired: ListExpiredHeldTasks is about to cancel it.
  AND (t.context->>'two_factor_hold' IS NULL
       OR (t.context->>'two_factor_hold')::timestamptz > now() - interval '24 hours')
  AND r.id = t.runtime_id AND r.owner_id = g.owner_id
  AND COALESCE(NULLIF(r.daemon_id, ''), r.id::text) = g.target_id
RETURNING t.*;

-- name: ListHeldTasksForUser :many
-- Runs waiting for this person's verification in a workspace, with what is
-- needed to say what each one is.
SELECT t.id, t.agent_id, t.runtime_id, t.issue_id, t.chat_session_id, t.doc_id, t.autopilot_run_id,
       t.originator_source, t.created_at,
       COALESCE(t.trigger_summary, '')::text AS trigger_summary,
       COALESCE(i.title, '')::text AS issue_title,
       COALESCE(i.number, 0)::int AS issue_number,
       i.project_id,
       ((t.context->>'two_factor_hold')::timestamptz + interval '24 hours')::timestamptz AS expires_at
FROM agent a
JOIN agent_task_queue t ON t.agent_id = a.id
LEFT JOIN issue i ON i.id = t.issue_id
WHERE a.workspace_id = @workspace_id
  AND t.status = 'deferred' AND t.context->>'two_factor_hold' IS NOT NULL
  AND t.originator_user_id = sqlc.arg(user_id)::uuid
ORDER BY t.created_at, t.id
LIMIT 200;

-- name: HasRunVerificationNotice :one
-- Whether the person's inbox already asks them to verify for another run on the
-- same issue. Runs without an issue count together.
SELECT (EXISTS (
    SELECT 1 FROM inbox_item n
    WHERE n.workspace_id = @workspace_id AND n.recipient_type = 'member' AND n.recipient_id = @user_id
      AND n.type = 'run_verification_required' AND NOT n.archived
      AND n.issue_id IS NOT DISTINCT FROM sqlc.narg(issue_id)::uuid
) AND EXISTS (
    SELECT 1 FROM agent a
    JOIN agent_task_queue t ON t.agent_id = a.id
    WHERE a.workspace_id = @workspace_id AND t.id <> @task_id
      AND t.issue_id IS NOT DISTINCT FROM sqlc.narg(issue_id)::uuid
      AND t.status = 'deferred' AND t.context->>'two_factor_hold' IS NOT NULL
      AND t.originator_user_id = sqlc.arg(user_id)::uuid
))::bool AS told;

-- name: HasHeldTaskInThread :one
-- Whether this person has a held run a new comment can join.
SELECT EXISTS (
    SELECT 1 FROM agent_task_queue t
    WHERE t.agent_id = @agent_id AND t.issue_id = @issue_id
      AND t.status = 'deferred' AND t.context->>'two_factor_hold' IS NOT NULL
      AND t.context->>'wakeup_id' IS NULL
      AND t.originator_user_id = sqlc.arg(user_id)::uuid
      AND t.comment_thread_id IS NOT DISTINCT FROM comment_thread_root_id(@thread_comment_id::uuid)
)::bool AS held;

-- name: ListOlderHeldAutopilotTasks :many
-- Held runs that earlier runs of the same autopilot started for this agent and
-- person. A newer held one replaces them. A comment on an issue the autopilot
-- created is somebody's own request and is left out.
SELECT older.* FROM agent_task_queue older
WHERE older.agent_id = @agent_id AND older.id <> @task_id
  AND older.status = 'deferred' AND older.context->>'two_factor_hold' IS NOT NULL
  AND older.trigger_comment_id IS NULL AND older.context->>'wakeup_id' IS NULL
  AND older.originator_user_id = sqlc.arg(user_id)::uuid
  AND EXISTS (
      SELECT 1 FROM autopilot_run r
      WHERE r.autopilot_id = @autopilot_id AND r.id <> @autopilot_run_id
        AND r.status IN ('issue_created', 'running')
        AND (r.id = older.autopilot_run_id OR r.issue_id = older.issue_id)
  );

-- name: ListExpiredHeldTasks :many
SELECT * FROM agent_task_queue
WHERE status = 'deferred' AND context->>'two_factor_hold' IS NOT NULL
  AND (context->>'two_factor_hold')::timestamptz <= now() - interval '24 hours'
ORDER BY created_at
LIMIT @max_rows;

-- name: ListHeldTasksOnMachine :many
-- Held runs that have nothing left to wait for once their machine is no longer
-- protected.
SELECT t.id FROM agent_runtime r
JOIN agent_task_queue t ON t.runtime_id = r.id
WHERE r.owner_id = @owner_id AND COALESCE(NULLIF(r.daemon_id, ''), r.id::text) = @target_id::text
  AND t.status = 'deferred' AND t.context->>'two_factor_hold' IS NOT NULL;

-- name: UnholdTasks :many
-- Hands runs back to the claim gate, which holds them again if they still
-- need it.
UPDATE agent_task_queue
SET context = context - 'two_factor_hold', fire_at = now()
WHERE id = ANY(@ids::uuid[]) AND status = 'deferred' AND context->>'two_factor_hold' IS NOT NULL
RETURNING *;

-- name: QueueReleasedTasks :many
-- PromoteDueDeferredTasksForRuntime for runs that just stopped waiting for
-- verification, whether or not their machine is online: they show as queued
-- like any other run. One whose slot is taken stays deferred and due, and is
-- promoted when the slot frees.
WITH due AS (
    SELECT t.id, t.issue_id,
           row_number() OVER (
               PARTITION BY t.issue_id, t.agent_id, t.comment_thread_id
               ORDER BY t.created_at, t.id
           ) AS rn
    FROM agent_task_queue t
    WHERE t.id = ANY(@ids::uuid[]) AND t.status = 'deferred' AND t.fire_at <= now()
      AND t.context->>'two_factor_hold' IS NULL
      AND NOT EXISTS (
        SELECT 1 FROM agent_task_queue occupant
        WHERE occupant.issue_id = t.issue_id
          AND occupant.agent_id = t.agent_id
          AND occupant.comment_thread_id IS NOT DISTINCT FROM t.comment_thread_id
          AND occupant.id <> t.id
          AND (
            occupant.status IN ('queued', 'dispatched')
            OR (occupant.status = 'deferred' AND occupant.context->>'channel_issue_media_pending' = 'true')
          )
      )
)
UPDATE agent_task_queue
SET status = 'queued'
WHERE id IN (SELECT id FROM due WHERE issue_id IS NULL OR rn = 1) AND status = 'deferred'
RETURNING *;

-- name: ListHeldTasksForAgent :many
SELECT id FROM agent_task_queue
WHERE agent_id = @agent_id AND status = 'deferred' AND context->>'two_factor_hold' IS NOT NULL;

-- name: ArchiveRunVerificationNotices :execrows
-- The person released runs: an inbox row that asked for it is dealt with once
-- no run on its issue is waiting. Rows without an issue go together.
UPDATE inbox_item SET archived = true, snoozed_until = NULL, snoozed_at = NULL, returned_at = NULL
WHERE inbox_item.workspace_id = @workspace_id
  AND recipient_type = 'member' AND recipient_id = sqlc.arg(user_id)::uuid
  AND type = 'run_verification_required' AND archived = false
  AND NOT EXISTS (
      SELECT 1 FROM agent a
      JOIN agent_task_queue t ON t.agent_id = a.id
      WHERE a.workspace_id = @workspace_id
        AND t.issue_id IS NOT DISTINCT FROM inbox_item.issue_id
        AND t.status = 'deferred' AND t.context->>'two_factor_hold' IS NOT NULL
        AND t.originator_user_id = sqlc.arg(user_id)::uuid
  );

-- name: DeleteTwoFactorRunDataForUser :exec
-- Account deletion. Policies go with the machines they protected.
WITH policies AS (
    DELETE FROM two_factor_policy WHERE two_factor_policy.owner_id = @user_id
), changes AS (
    DELETE FROM two_factor_policy_change WHERE two_factor_policy_change.owner_id = @user_id OR two_factor_policy_change.changed_by = @user_id
), instruction_changes AS (
    DELETE FROM agent_instruction_change WHERE agent_instruction_change.user_id = @user_id
)
DELETE FROM two_factor_grant WHERE two_factor_grant.user_id = @user_id OR two_factor_grant.owner_id = @user_id;
