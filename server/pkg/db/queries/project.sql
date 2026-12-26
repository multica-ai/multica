-- name: ListProjects :many
SELECT * FROM project
WHERE workspace_id = $1
  AND (sqlc.narg('status')::text IS NULL OR status = sqlc.narg('status'))
  AND (sqlc.narg('priority')::text IS NULL OR priority = sqlc.narg('priority'))
  AND (sqlc.arg('include_archived')::boolean OR archived_at IS NULL)
ORDER BY created_at DESC;

-- name: ArchiveProject :one
-- Guarded on archived_at IS NULL so a repeated archive keeps the first
-- actor and time; no row means it was already archived (or is gone).
-- Also turns off proactive check-in and clears its next schedule so restoring
-- the project requires explicitly re-enabling proactive check-in.
UPDATE project SET
    archived_at = now(),
    archived_by_type = sqlc.narg('archived_by_type'),
    archived_by_id = sqlc.narg('archived_by_id'),
    checkin_enabled = FALSE,
    checkin_next_at = NULL,
    checkin_paused_reason = CASE
        WHEN checkin_enabled THEN 'project_closed'
        ELSE checkin_paused_reason
    END,
    updated_at = now()
WHERE id = $1 AND workspace_id = $2 AND archived_at IS NULL
RETURNING *;

-- name: RestoreProject :one
UPDATE project SET
    archived_at = NULL,
    archived_by_type = NULL,
    archived_by_id = NULL,
    updated_at = now()
WHERE id = $1 AND workspace_id = $2 AND archived_at IS NOT NULL
RETURNING *;

-- name: GetProjectInWorkspace :one
SELECT * FROM project
WHERE id = $1 AND workspace_id = $2;

-- name: LockProjectForChatSessionCreate :one
-- Conflicts with project deletion so a chat session cannot commit a soft
-- project reference after the delete transaction has swept existing sessions.
SELECT id FROM project
WHERE id = $1 AND workspace_id = $2
FOR KEY SHARE;

-- name: LockProjectForDelete :one
-- Serializes project deletion with every write that names the project: chat
-- session creation, CreateIssue / UpdateIssue / CreateProjectResource (FOR KEY
-- SHARE) and autopilot saves (LockAutopilotProject). The handler locks, clears
-- every reference (DetachProjectReferences), and deletes the project in one
-- transaction.
SELECT id FROM project
WHERE id = $1 AND workspace_id = $2
FOR UPDATE;

-- name: CreateProject :one
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO project (
    workspace_id, title, description, icon, status,
    lead_type, lead_id, priority, start_date, due_date, workflow_id,
    creator_type, creator_id
)
SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
RETURNING *;

-- name: UpdateProject :one
UPDATE project SET
    title = COALESCE(sqlc.narg('title'), title),
    description = CASE WHEN sqlc.arg('description_set')::boolean THEN sqlc.narg('description') ELSE description END,
    description_revision = CASE WHEN sqlc.arg('description_set')::boolean THEN description_revision + 1 ELSE description_revision END,
    overview_updated_at = CASE WHEN sqlc.arg('description_set')::boolean THEN now() ELSE overview_updated_at END,
    icon = CASE WHEN sqlc.arg('icon_set')::boolean THEN sqlc.narg('icon') ELSE icon END,
    status = COALESCE(sqlc.narg('status'), status),
    priority = COALESCE(sqlc.narg('priority'), priority),
    lead_type = CASE WHEN sqlc.arg('lead_type_set')::boolean THEN sqlc.narg('lead_type') ELSE lead_type END,
    lead_id = CASE WHEN sqlc.arg('lead_id_set')::boolean THEN sqlc.narg('lead_id') ELSE lead_id END,
    start_date = CASE WHEN sqlc.arg('start_date_set')::boolean THEN sqlc.narg('start_date') ELSE start_date END,
    due_date = CASE WHEN sqlc.arg('due_date_set')::boolean THEN sqlc.narg('due_date') ELSE due_date END,
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: LockProjectForDescriptionUpdate :one
SELECT * FROM project
WHERE id = $1 AND workspace_id = $2
FOR UPDATE;

-- name: UpdateProjectDescription :one
UPDATE project SET
    description = sqlc.narg('description'),
    description_revision = description_revision + 1,
    overview_updated_at = now(),
    updated_at = now()
WHERE id = $1 AND workspace_id = $2
RETURNING *;

-- name: TouchProjectResourcesUpdatedAt :exec
UPDATE project
SET resources_updated_at = now()
WHERE id = $1 AND workspace_id = $2;

-- name: SetProjectLeadAgentAndChatSession :one
UPDATE project SET
    lead_agent_id = sqlc.narg('lead_agent_id'),
    chat_session_id = COALESCE(sqlc.narg('chat_session_id'), chat_session_id),
    updated_at = now()
WHERE id = $1 AND workspace_id = $2
RETURNING *;

-- name: DeleteProject :exec
-- Defense-in-depth: workspace_id is a SQL-layer tenant guard. See DeleteIssue.
DELETE FROM project WHERE id = $1 AND workspace_id = $2;

-- name: DetachProjectReferences :exec
-- Replaces the delete actions of the legacy foreign keys to project
-- (MUL-11572): issues and autopilots stay, without a project; resources go.
-- Runs after LockProjectForDelete, so no write that names the project is in
-- flight. Each statement uses the index that leads with project_id.
WITH removed_channel_posts AS (
    DELETE FROM project_channel_post WHERE project_id = @project_id AND workspace_id = @workspace_id
), removed_channel_readers AS (
    DELETE FROM project_channel_reader WHERE project_id = @project_id AND workspace_id = @workspace_id
), removed_member_chats AS (
    DELETE FROM project_member_chat WHERE project_id = @project_id AND workspace_id = @workspace_id
), detached_issues AS (
    UPDATE issue SET project_id = NULL
    WHERE issue.project_id = @project_id AND issue.workspace_id = @workspace_id
), detached_autopilots AS (
    UPDATE autopilot SET project_id = NULL
    WHERE autopilot.project_id = @project_id AND autopilot.workspace_id = @workspace_id
)
DELETE FROM project_resource
WHERE project_resource.project_id = @project_id AND project_resource.workspace_id = @workspace_id;

-- name: GetProjectIssueStats :many
-- done_count counts every terminal issue (done and closed categories) and
-- keeps that meaning for older clients; completed_count is the done category
-- alone, so cancelled = done_count - completed_count.
SELECT project_id,
       count(*)::bigint AS total_count,
       count(*) FILTER (WHERE status = ANY(sqlc.arg('terminal_status_keys')::text[]))::bigint AS done_count,
       count(*) FILTER (WHERE status = ANY(sqlc.arg('completed_status_keys')::text[]))::bigint AS completed_count,
       count(*) FILTER (WHERE status = ANY(sqlc.arg('started_status_keys')::text[]))::bigint AS started_count,
       max(GREATEST(updated_at, last_activity_at))::timestamptz AS last_issue_activity_at
FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND project_id = ANY(sqlc.arg('project_ids')::uuid[])
GROUP BY project_id;

-- name: ListProjectProgressIssues :many
SELECT id, status, assignee_type, assignee_id, created_at,
       ARRAY(
           SELECT il.label_id FROM issue_to_label il
           WHERE il.issue_id = issue.id
           ORDER BY il.label_id
       )::uuid[] AS label_ids
FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND project_id = sqlc.arg('project_id')::uuid;

-- name: ListIssueStatusChangesSince :many
SELECT issue_id, details, created_at
FROM activity_log
WHERE workspace_id = sqlc.arg('workspace_id')::uuid
  AND issue_id = ANY(sqlc.arg('issue_ids')::uuid[])
  AND action = 'status_changed'
  AND created_at >= sqlc.arg('since')::timestamptz
ORDER BY created_at, id;

-- name: ListProjectActivity :many
-- The newest activity on a project's issues, newest first, keyset-paged on
-- (created_at, id). An infinite before_at reads the first page. Only the
-- changes a person following the project acts on are read, so description
-- autosaves, run bookkeeping and squad evaluations stay on the issue's own
-- timeline. The action list must match the predicate of
-- idx_activity_log_project_feed (migration 983) word for word: the page is
-- picked from that index alone, each issue's newest rows first, and only the
-- rows on the page are read from the heap. (MUL-11444)
WITH page AS (
    SELECT f.id, i.number, i.title, i.status
    FROM issue i
    CROSS JOIN LATERAL (
        SELECT a.id, a.created_at
        FROM activity_log a
        WHERE a.issue_id = i.id
          AND a.action IN ('created', 'status_changed', 'assignee_changed', 'priority_changed',
                           'start_date_changed', 'due_date_changed', 'title_changed', 'duplicate_marked')
          AND (a.created_at, a.id) < (sqlc.arg('before_at')::timestamptz, sqlc.arg('before_id')::uuid)
        ORDER BY a.created_at DESC, a.id DESC
        LIMIT sqlc.arg('row_limit')
    ) f
    WHERE i.workspace_id = sqlc.arg('workspace_id')::uuid
      AND i.project_id = sqlc.arg('project_id')::uuid
    ORDER BY f.created_at DESC, f.id DESC
    LIMIT sqlc.arg('row_limit')
)
SELECT a.id, a.issue_id, a.actor_type, a.actor_id, a.action, a.details, a.created_at,
       page.number AS issue_number, page.title AS issue_title, page.status AS issue_status
FROM page
JOIN activity_log a ON a.id = page.id
ORDER BY a.created_at DESC, a.id DESC;

-- name: LockAutopilotProject :one
-- Concurrent saves may share the lock, but archiving must wait until the
-- autopilot is visible to the archive transaction's pause sweep.
SELECT archived_at FROM project
WHERE id = $1 AND workspace_id = $2
FOR SHARE;

-- name: UpdateProjectCheckinConfig :one
UPDATE project SET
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
WHERE id = $1 AND workspace_id = $2
RETURNING *;

-- name: UpdateProjectCheckinInstructions :one
-- Separate from the schedule: editing the text never moves the next check-in.
UPDATE project SET
    checkin_instructions = sqlc.narg('checkin_instructions'),
    updated_at = now()
WHERE id = $1 AND workspace_id = $2
RETURNING *;

-- name: ListDueProjectCheckinIDs :many
SELECT id FROM project
WHERE checkin_enabled = TRUE
  AND channel_checkin_user_id IS NULL
  AND archived_at IS NULL
  AND lead_agent_id IS NOT NULL
  AND chat_session_id IS NOT NULL
  AND checkin_next_at IS NOT NULL
  AND checkin_next_at <= now()
  -- Leave a due slot intact while a check-in is in flight. Don't let a
  -- batch of long-running reviews starve other projects in the meantime.
  AND NOT EXISTS (
    SELECT 1 FROM agent_task_queue t
    WHERE t.chat_session_id = project.chat_session_id
      AND (t.id = project.checkin_last_task_id OR t.chat_input_task_id = project.checkin_last_task_id)
      AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
  )
ORDER BY checkin_next_at ASC
LIMIT $1;

-- name: LockProjectForCheckin :one
SELECT * FROM project
WHERE id = $1
FOR UPDATE;

-- name: IsProjectCheckinTask :one
-- Both scheduled and manual check-ins (including retries) are advisory.
SELECT EXISTS (
    SELECT 1
    FROM agent_task_queue t
    JOIN agent_task_queue root ON root.id = COALESCE(t.chat_input_task_id, t.id)
    WHERE t.id = $1 AND t.chat_session_id = root.chat_session_id
      AND root.autopilot_run_id IS NULL
      AND (root.context @> '{"project_checkin":true}'::jsonb OR EXISTS (
          SELECT 1 FROM chat_message m
          WHERE m.task_id = root.id AND m.role = 'user' AND m.message_kind = 'project_checkin'
      ))
) AS advisory_only;

-- name: GetProjectCheckinRun :one
-- Retries share the original input. Read the snapshot from that input's
-- owner and the committed outcome from the latest attempt.
SELECT root.context, root.created_at, t.status, t.completed_at, t.failure_reason,
       (SELECT m.id FROM chat_message m
        WHERE m.task_id = t.id AND m.chat_session_id = t.chat_session_id
          AND m.role = 'assistant'
          -- A human reply in a legacy mixed turn belongs only in the chat.
          AND NOT EXISTS (
              SELECT 1 FROM chat_message u
              WHERE u.task_id IN (root.id, t.id) AND u.role = 'user' AND u.message_kind = 'message'
          )
        ORDER BY m.created_at DESC LIMIT 1) AS message_id
FROM agent_task_queue root
JOIN agent_task_queue t ON t.chat_session_id = root.chat_session_id
  AND (t.id = root.id OR t.chat_input_task_id = root.id)
WHERE root.id = @task_id AND root.chat_session_id = @chat_session_id
ORDER BY t.created_at DESC, t.id DESC
LIMIT 1;

-- name: GetLastProjectCheckinBrief :one
-- The newest brief a check-in sent to this chat. Silent turns leave none.
SELECT m.content, m.created_at
FROM chat_message m
JOIN agent_task_queue t ON t.id = m.task_id
JOIN agent_task_queue root ON root.id = COALESCE(t.chat_input_task_id, t.id)
WHERE m.chat_session_id = $1 AND m.role = 'assistant'
  AND t.status = 'completed'
  AND root.context @> '{"project_checkin":true}'::jsonb
ORDER BY m.created_at DESC, m.id DESC
LIMIT 1;

-- name: RecordProjectCheckinResult :one
UPDATE project SET
    checkin_enabled = $2,
    checkin_paused_reason = sqlc.narg('checkin_paused_reason'),
    checkin_last_checked_at = $3,
    checkin_last_outcome = sqlc.narg('checkin_last_outcome'),
    checkin_last_note = sqlc.narg('checkin_last_note'),
    checkin_last_task_id = COALESCE(sqlc.narg('checkin_last_task_id'), checkin_last_task_id),
    checkin_next_at = sqlc.narg('checkin_next_at'),
    checkin_last_overview_hash = COALESCE(sqlc.narg('checkin_last_overview_hash'), checkin_last_overview_hash),
    checkin_last_resources_hash = COALESCE(sqlc.narg('checkin_last_resources_hash'), checkin_last_resources_hash)
WHERE id = $1
RETURNING *;

-- name: RecordProjectCheckinSilent :one
UPDATE project SET
    checkin_last_outcome = 'checked_in_silent',
    checkin_last_note = $3,
    checkin_last_silent_task_id = $4
WHERE id = $1 AND workspace_id = $2 AND channel_checkin_user_id IS NULL
RETURNING *;

-- name: TouchProjectCheckinActivityByChatSession :one
UPDATE project SET
    checkin_last_activity_at = now()
WHERE workspace_id = $1 AND chat_session_id = $2 AND channel_checkin_user_id IS NULL
RETURNING *;

-- name: ShouldSilenceProjectCheckin :one
-- A retry shares the original input, but must earn its own silent receipt.
-- A user message (including an old steer) always takes precedence.
-- The session supplies the workspace, which idx_project_chat_session starts
-- with: without it, every check-in reads all projects on the server. A subquery
-- rather than a join, so that the workspace is always an index condition.
SELECT ((@empty_reply::boolean OR EXISTS (
    SELECT 1 FROM project p
    WHERE p.workspace_id = (SELECT s.workspace_id FROM chat_session s WHERE s.id = @chat_session_id)
      AND p.chat_session_id = @chat_session_id AND p.checkin_last_silent_task_id = @task_id
) OR EXISTS (
    SELECT 1 FROM project_member_chat mc
    WHERE mc.chat_session_id = @chat_session_id AND mc.checkin_last_silent_task_id = @task_id
)) AND NOT EXISTS (
    SELECT 1 FROM chat_message u
    WHERE u.task_id IN (@input_task_id, @task_id) AND u.role = 'user' AND u.message_kind = 'message'
))::boolean AS is_silent;

-- name: GetGuidedProject :one
-- The project onboarding created for this person in this workspace (MUL-11767):
-- the one whose own chat starts with the product-written opening.
SELECT p.* FROM chat_session cs
JOIN project p ON p.id = cs.project_id AND p.workspace_id = cs.workspace_id
WHERE cs.workspace_id = $1 AND cs.creator_id = $2 AND cs.is_project_main
  AND EXISTS (
    SELECT 1 FROM chat_message m
    WHERE m.chat_session_id = cs.id AND m.message_kind = 'project_opening'
  )
ORDER BY cs.created_at
LIMIT 1;

-- name: ListGuidedProjectsByLeadAgent :many
SELECT DISTINCT p.id FROM chat_session cs
JOIN project p ON p.id = cs.project_id AND p.workspace_id = cs.workspace_id
WHERE cs.workspace_id = $1 AND cs.agent_id = $2 AND cs.is_project_main
  AND EXISTS (
    SELECT 1 FROM chat_message m
    WHERE m.chat_session_id = cs.id AND m.message_kind = 'project_opening'
  );

-- name: ChatSessionHasProjectOpening :one
SELECT EXISTS (
    SELECT 1 FROM chat_message
    WHERE chat_session_id = $1 AND message_kind = 'project_opening'
);
