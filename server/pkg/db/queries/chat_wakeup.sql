-- name: CreateChatWakeup :one
INSERT INTO chat_wakeup (
    id, workspace_id, chat_session_id, agent_id, requester_id,
    source_task_id, source_message_id, title, instruction, kind,
    condition, interval_seconds, fire_at, next_eval_at, expires_at
) VALUES (
    @id, @workspace_id, @chat_session_id, @agent_id, @requester_id,
    sqlc.narg(source_task_id), sqlc.narg(source_message_id), @title, @instruction, @kind,
    sqlc.narg(condition), sqlc.narg(interval_seconds), sqlc.narg(fire_at), @next_eval_at, @expires_at
)
RETURNING *;

-- name: GetChatWakeup :one
SELECT * FROM chat_wakeup WHERE id = $1;

-- name: GetChatWakeupInSession :one
SELECT * FROM chat_wakeup
WHERE id = @id AND chat_session_id = @chat_session_id;

-- name: LockChatWakeupInSession :one
SELECT * FROM chat_wakeup
WHERE id = @id AND chat_session_id = @chat_session_id
FOR UPDATE;

-- name: LockChatWakeup :one
SELECT * FROM chat_wakeup
WHERE id = $1
FOR UPDATE;

-- name: CountActiveChatWakeupsForSession :one
SELECT count(*) FROM chat_wakeup
WHERE chat_session_id = $1 AND status = 'active';

-- name: CountActiveChatWakeupsForRequester :one
SELECT count(*) FROM chat_wakeup
WHERE workspace_id = @workspace_id AND requester_id = @requester_id AND status = 'active';

-- name: ListChatWakeupsForSession :many
-- Active wakeups plus the ones that ended in the last week, newest first. The
-- last turn's status (after any auto-retry) lets a client tell a report that
-- is waiting, running, delivered or failed apart.
SELECT
    w.*,
    COALESCE(t.status, '')::text AS last_task_status
FROM chat_wakeup AS w
LEFT JOIN LATERAL (
    SELECT status FROM agent_task_queue
    WHERE chat_session_id = w.chat_session_id
      AND (id = w.last_task_id OR chat_input_task_id = w.last_task_id)
    ORDER BY created_at DESC
    LIMIT 1
) AS t ON w.last_task_id IS NOT NULL
WHERE w.chat_session_id = @chat_session_id
  AND (w.status = 'active' OR w.ended_at > now() - interval '7 days')
ORDER BY (w.status = 'active') DESC, w.created_at DESC
LIMIT 50;

-- name: ListChatWakeupsForSessionOwner :many
-- The wakeups of every conversation one person owns in one workspace: the
-- active ones and those that ended in the last week. Archived conversations
-- are skipped; their wakeups ended when they were archived.
SELECT
    w.*,
    COALESCE(t.status, '')::text AS last_task_status,
    s.title AS chat_session_title,
    s.project_id AS session_project_id,
    s.is_project_main AS session_is_project_main,
    COALESCE(p.title, '')::text AS project_title
FROM chat_wakeup AS w
JOIN chat_session AS s ON s.id = w.chat_session_id
LEFT JOIN project AS p ON p.id = s.project_id
LEFT JOIN LATERAL (
    SELECT status FROM agent_task_queue
    WHERE chat_session_id = w.chat_session_id
      AND (id = w.last_task_id OR chat_input_task_id = w.last_task_id)
    ORDER BY created_at DESC
    LIMIT 1
) AS t ON w.last_task_id IS NOT NULL
WHERE w.workspace_id = @workspace_id
  AND s.creator_id = @owner_id
  AND s.status = 'active'
  AND (w.status = 'active' OR w.ended_at > now() - interval '7 days')
ORDER BY (w.status = 'active') DESC, w.created_at DESC
LIMIT 100;

-- name: ListProjectChannelWakeups :many
-- What the lead still owes a project's main channel, across its discussions:
-- recent reports that were not delivered, then active wakeups by deadline.
SELECT
    sqlc.embed(w),
    COALESCE(t.status, '')::text AS last_task_status,
    COALESCE(u.name, '')::text AS requester_name
FROM chat_session AS s
JOIN chat_wakeup AS w ON w.chat_session_id = s.id
LEFT JOIN "user" AS u ON u.id = w.requester_id
LEFT JOIN LATERAL (
    SELECT status FROM agent_task_queue
    WHERE chat_session_id = w.chat_session_id
      AND (id = w.last_task_id OR chat_input_task_id = w.last_task_id)
    ORDER BY created_at DESC
    LIMIT 1
) AS t ON w.last_task_id IS NOT NULL
WHERE s.workspace_id = @workspace_id
  AND s.project_id = @project_id
  AND s.is_project_channel
  AND s.status = 'active'
  AND (w.status = 'active'
       OR (w.status IN ('fired', 'expired') AND w.ended_at > now() - interval '7 days' AND t.status <> 'completed'))
ORDER BY (w.status = 'active'), w.expires_at
LIMIT 100;

-- name: ListDueChatWakeups :many
SELECT id, updated_at FROM chat_wakeup
WHERE status = 'active' AND next_eval_at <= now()
ORDER BY next_eval_at ASC
LIMIT @row_limit;

-- name: SetChatWakeupEvaluation :exec
UPDATE chat_wakeup
SET condition_state = @condition_state,
    next_eval_at = @next_eval_at,
    last_error = sqlc.narg(last_error),
    updated_at = now()
WHERE id = @id;

-- name: DeferChatWakeup :exec
UPDATE chat_wakeup
SET next_eval_at = @next_eval_at,
    last_error = sqlc.narg(last_error),
    updated_at = now()
WHERE id = @id AND status = 'active' AND updated_at = @expected_updated_at;

-- name: RecordChatWakeupFire :one
-- One turn was started for this wakeup. A one-shot wakeup ends here; a check
-- stays active and is next evaluated at next_eval_at.
UPDATE chat_wakeup
SET last_task_id = @task_id,
    last_fired_at = now(),
    check_count = check_count + CASE WHEN kind = 'check' AND @end_status::text = '' THEN 1 ELSE 0 END,
    status = CASE WHEN @end_status::text = '' THEN status ELSE @end_status::text END,
    end_reason = CASE WHEN @end_status::text = '' THEN end_reason ELSE @end_reason::text END,
    ended_at = CASE WHEN @end_status::text = '' THEN ended_at ELSE now() END,
    next_eval_at = @next_eval_at,
    last_check_note = NULL,
    last_error = NULL,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: RecordChatWakeupRetry :one
-- The person re-ran an ended wakeup's failed turn. Status and end stay.
UPDATE chat_wakeup
SET last_task_id = @task_id,
    last_fired_at = now(),
    last_error = NULL,
    updated_at = now()
WHERE id = @id
RETURNING *;

-- name: EndChatWakeup :one
UPDATE chat_wakeup
SET status = @status,
    end_reason = @end_reason,
    ended_at = now(),
    last_error = sqlc.narg(last_error),
    updated_at = now()
WHERE id = @id AND status = 'active'
RETURNING *;

-- name: RestoreChatWakeup :one
-- Undo of a person's own cancel. Everything the wakeup was waiting on stays as
-- it was, so one that came due in between runs on the next tick.
UPDATE chat_wakeup
SET status = 'active',
    end_reason = NULL,
    ended_at = NULL,
    updated_at = now()
WHERE id = @id AND status = 'cancelled' AND end_reason = 'cancelled_by_user'
RETURNING *;

-- name: FailChatWakeup :one
-- A decision can fail after the row lock is released. Only end the version
-- that was evaluated, even if a newer version is still active.
UPDATE chat_wakeup
SET status = 'failed',
    end_reason = @end_reason,
    ended_at = now(),
    last_error = @last_error,
    updated_at = now()
WHERE id = @id AND status = 'active' AND updated_at = @updated_at
RETURNING *;

-- name: UpdateChatWakeupConfig :one
UPDATE chat_wakeup
SET title = @title,
    instruction = @instruction,
    condition = sqlc.narg(condition),
    condition_state = @condition_state,
    interval_seconds = sqlc.narg(interval_seconds),
    fire_at = sqlc.narg(fire_at),
    next_eval_at = @next_eval_at,
    expires_at = @expires_at,
    last_error = NULL,
    updated_at = now()
WHERE id = @id AND status = 'active'
RETURNING *;

-- name: CheckInChatWakeup :one
UPDATE chat_wakeup
SET last_check_note = @note,
    last_checked_at = now(),
    last_checkin_task_id = @task_id,
    updated_at = now()
WHERE id = @id AND kind = 'check' AND status = 'active'
  AND last_task_id = @expected_last_task_id
RETURNING *;

-- name: SilentFinishChatWakeup :one
-- Ends a wakeup turn quietly (for any kind: condition, at, or check) when the
-- agent determines nothing needs to interrupt the user (e.g. requester already
-- handled the watched issue in Inbox). Suppresses reply & cleans up hidden input.
-- Only transitions active wakeups (checks) or freshly fired one-shot/manual
-- wakeups — never overwrites cancelled, failed, expired, or already-finished rows.
UPDATE chat_wakeup
SET status = 'fired',
    end_reason = 'silent_dismissed',
    ended_at = COALESCE(ended_at, now()),
    last_check_note = @note,
    last_checked_at = now(),
    last_checkin_task_id = @task_id,
    updated_at = now()
WHERE id = @id
  AND last_task_id = @expected_last_task_id
  AND (
      status = 'active'
      OR (status = 'fired' AND end_reason IN ('condition', 'time', 'manual', 'silent_dismissed'))
  )
RETURNING *;

-- name: LockActiveChatWakeupsForSession :many
SELECT * FROM chat_wakeup
WHERE chat_session_id = $1 AND status = 'active'
ORDER BY id
FOR UPDATE;

-- name: ReassignChatWakeupAgent :one
UPDATE chat_wakeup
SET agent_id = @agent_id,
    updated_at = now()
WHERE id = @id AND status = 'active'
RETURNING *;

-- name: EndActiveChatWakeupsForSession :many
UPDATE chat_wakeup
SET status = 'cancelled',
    end_reason = @end_reason,
    ended_at = now(),
    updated_at = now()
WHERE chat_session_id = @chat_session_id AND status = 'active'
RETURNING *;

-- name: EndActiveChatWakeupsForRequester :execrows
-- A departing member's chat wakeups would start turns answering to someone
-- who is no longer in the workspace.
UPDATE chat_wakeup
SET status = 'cancelled',
    end_reason = 'member_removed',
    ended_at = now(),
    updated_at = now()
WHERE workspace_id = @workspace_id AND requester_id = @requester_id AND status = 'active';

-- name: GetChatWakeupInputForTask :one
-- The hidden wakeup or project check-in row a turn was started for, if any.
-- $1 is the task's input owner (chat_input_task_id), so an auto-retry finds
-- its root's row.
SELECT * FROM chat_message
WHERE task_id = $1 AND role = 'user' AND message_kind IN ('wakeup', 'project_checkin')
LIMIT 1;

-- name: DeleteChatWakeupInput :exec
DELETE FROM chat_message
WHERE id = $1 AND message_kind IN ('wakeup', 'project_checkin');

-- name: DeleteHiddenSystemChatInputsForTask :exec
DELETE FROM chat_message
WHERE task_id = $1
  AND role = 'user'
  AND message_kind IN ('wakeup', 'project_checkin', 'project_kickoff');

-- name: GetChatWakeupTaskStatus :one
-- The status of a wakeup turn, following its auto-retries: they share the
-- turn's input owner, and the newest one is the turn's current state.
SELECT status FROM agent_task_queue
WHERE chat_session_id = @chat_session_id
  AND (id = @task_id OR chat_input_task_id = @task_id)
ORDER BY created_at DESC
LIMIT 1;

-- name: DeleteChatWakeupsBySession :exec
-- chat_wakeup has no chat_session FK; DeleteChatSession removes them in its
-- transaction.
DELETE FROM chat_wakeup WHERE chat_session_id = $1;

-- name: DeleteChatWakeup :exec
-- Drops a wakeup whose conversation no longer exists.
DELETE FROM chat_wakeup WHERE id = $1;

-- name: DeleteChatWakeupsBySystemRuntimeAgents :exec
-- System agents' sessions are deleted with the agents on runtime teardown;
-- their wakeups go first, while the join can still find them.
DELETE FROM chat_wakeup
WHERE chat_session_id IN (
    SELECT cs.id FROM chat_session cs JOIN agent a ON a.id = cs.agent_id
    WHERE a.runtime_id = $1 AND a.kind = 'system'
);
