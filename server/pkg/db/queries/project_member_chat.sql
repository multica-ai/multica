-- One member's own Lead Agent, chat and check-in in a project (MUL-12129). The
-- project row holds the same state for the owner of its original chat. Writers
-- hold the project row lock, which serializes a member's first open, a lead
-- swap and the scheduler.

-- name: GetProjectMemberChat :one
SELECT * FROM project_member_chat
WHERE project_id = $1 AND user_id = $2 AND workspace_id = $3;

-- name: GetProjectMemberChatBySession :one
SELECT * FROM project_member_chat
WHERE chat_session_id = $1 AND workspace_id = $2;

-- name: ListProjectMemberChatsForUser :many
SELECT * FROM project_member_chat
WHERE project_id = ANY(@project_ids::uuid[]) AND user_id = @user_id AND workspace_id = @workspace_id;

-- name: ListProjectMemberChatsByProject :many
-- Ordered so that every caller locks the chats in the same order.
SELECT * FROM project_member_chat
WHERE project_id = $1 AND workspace_id = $2
ORDER BY chat_session_id;

-- name: SaveProjectMemberChat :one
INSERT INTO project_member_chat (project_id, user_id, workspace_id, lead_agent_id, chat_session_id)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (project_id, user_id) DO UPDATE SET
    lead_agent_id = EXCLUDED.lead_agent_id,
    chat_session_id = EXCLUDED.chat_session_id,
    updated_at = now()
RETURNING *;

-- name: ClearProjectMemberChatLead :one
-- Ends the member's chat but keeps its history for the next pick.
UPDATE project_member_chat SET
    lead_agent_id = NULL,
    updated_at = now()
WHERE project_id = $1 AND user_id = $2
RETURNING *;

-- name: DisableArchivedProjectMemberCheckins :exec
-- Archive disables all schedules. Restore keeps schedules configured while
-- archived. Saving instructions or a lead also changes updated_at, but does
-- not refresh checkin_last_activity_at.
UPDATE project_member_chat SET
    checkin_enabled = FALSE,
    checkin_next_at = NULL,
    checkin_paused_reason = CASE
        WHEN checkin_enabled THEN 'project_closed'
        ELSE checkin_paused_reason
    END,
    updated_at = now()
WHERE project_id = $1 AND workspace_id = $2
  AND (checkin_enabled OR checkin_next_at IS NOT NULL)
  AND (sqlc.narg('activity_through')::timestamptz IS NULL
       OR checkin_last_activity_at IS NULL
       OR checkin_last_activity_at <= sqlc.narg('activity_through')::timestamptz);

-- name: UpdateProjectMemberChatCheckinConfig :one
UPDATE project_member_chat SET
    checkin_enabled = $3,
    checkin_interval_seconds = $4,
    checkin_quiet_hours = CASE
      WHEN @checkin_quiet_hours_clear::boolean THEN NULL
      ELSE COALESCE(sqlc.narg('checkin_quiet_hours')::jsonb, checkin_quiet_hours)
    END,
    checkin_daily_time = COALESCE(sqlc.narg('checkin_daily_time')::jsonb, checkin_daily_time),
    checkin_paused_reason = sqlc.narg('checkin_paused_reason'),
    checkin_next_at = sqlc.narg('checkin_next_at'),
    checkin_last_activity_at = COALESCE(sqlc.narg('checkin_last_activity_at'), checkin_last_activity_at),
    updated_at = now()
WHERE project_id = $1 AND user_id = $2
RETURNING *;

-- name: UpdateProjectMemberChatCheckinInstructions :one
UPDATE project_member_chat SET
    checkin_instructions = sqlc.narg('checkin_instructions'),
    updated_at = now()
WHERE project_id = $1 AND user_id = $2
RETURNING *;

-- name: ListDueProjectMemberChatCheckins :many
SELECT mc.project_id, mc.user_id FROM project_member_chat mc
JOIN project p ON p.id = mc.project_id
WHERE mc.checkin_enabled = TRUE
  AND mc.lead_agent_id IS NOT NULL
  AND mc.checkin_next_at IS NOT NULL
  AND mc.checkin_next_at <= now()
  AND p.archived_at IS NULL
  -- As in ListDueProjectCheckinIDs: leave a due slot alone while its review runs.
  AND NOT EXISTS (
    SELECT 1 FROM agent_task_queue t
    WHERE t.chat_session_id = mc.chat_session_id
      AND (t.id = mc.checkin_last_task_id OR t.chat_input_task_id = mc.checkin_last_task_id)
      AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
  )
ORDER BY mc.checkin_next_at ASC
LIMIT $1;

-- name: RecordProjectMemberChatCheckinResult :one
UPDATE project_member_chat SET
    checkin_enabled = $3,
    checkin_paused_reason = sqlc.narg('checkin_paused_reason'),
    checkin_last_checked_at = $4,
    checkin_last_outcome = sqlc.narg('checkin_last_outcome'),
    checkin_last_note = sqlc.narg('checkin_last_note'),
    checkin_last_task_id = COALESCE(sqlc.narg('checkin_last_task_id'), checkin_last_task_id),
    checkin_next_at = sqlc.narg('checkin_next_at'),
    checkin_last_overview_hash = COALESCE(sqlc.narg('checkin_last_overview_hash'), checkin_last_overview_hash),
    checkin_last_resources_hash = COALESCE(sqlc.narg('checkin_last_resources_hash'), checkin_last_resources_hash)
WHERE project_id = $1 AND user_id = $2
RETURNING *;

-- name: RecordProjectMemberChatCheckinSilent :one
UPDATE project_member_chat SET
    checkin_last_outcome = 'checked_in_silent',
    checkin_last_note = $3,
    checkin_last_silent_task_id = $4
WHERE project_id = $1 AND user_id = $2
RETURNING *;

-- name: TouchProjectMemberChatCheckinActivity :one
UPDATE project_member_chat SET checkin_last_activity_at = now()
WHERE chat_session_id = $1 AND workspace_id = $2
RETURNING *;

-- name: DeleteProjectMemberChatBySession :exec
DELETE FROM project_member_chat
WHERE chat_session_id = $1 AND workspace_id = $2;
