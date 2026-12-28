-- name: LockRunningChatTaskForSupplement :one
SELECT t.* FROM agent_task_queue t
JOIN chat_session cs ON cs.id = t.chat_session_id
JOIN task_supplement_capability cap ON cap.task_id = t.id
WHERE t.chat_session_id = @chat_session_id
  AND t.agent_id = cs.agent_id
  AND t.status = 'running'
  AND t.regenerate_quick_actions_for IS NULL
  AND cap.capability = 'task-supplement-v1'
  -- A pre-upgrade daemon may have negotiated a capability for this check-in.
  AND NOT EXISTS (
      SELECT 1 FROM chat_message m
      WHERE t.autopilot_run_id IS NULL AND m.task_id = COALESCE(t.chat_input_task_id, t.id)
        AND m.role = 'user' AND m.message_kind = 'project_checkin'
  )
  AND NOT EXISTS (SELECT 1 FROM channel_chat_session_binding b WHERE b.chat_session_id = t.chat_session_id)
ORDER BY t.created_at, t.id
LIMIT 1
FOR UPDATE OF t;

-- name: CreateChatTaskSupplement :exec
INSERT INTO chat_task_supplement (task_id, message_id, chat_session_id, workspace_id, author_id, status)
VALUES (@task_id, @message_id, @chat_session_id, @workspace_id, @author_id, 'pending');

-- name: ClaimNextChatTaskSupplement :one
WITH next AS MATERIALIZED (
    SELECT s.message_id FROM chat_task_supplement s
    JOIN agent_task_queue t ON t.id = s.task_id
    JOIN chat_session cs ON cs.id = t.chat_session_id
    WHERE s.task_id = @task_id
      AND s.status = 'pending'
      AND t.status = 'running'
      AND cs.status = 'active' AND NOT cs.is_project_channel
      AND cs.agent_id = t.agent_id
      AND (
          NOT cs.is_project_main
          OR EXISTS (
              SELECT 1 FROM project p
              WHERE p.chat_session_id = cs.id
                AND p.workspace_id = cs.workspace_id
                AND p.archived_at IS NULL
                AND p.lead_agent_id = t.agent_id
          )
          OR EXISTS (
              SELECT 1 FROM project_member_chat mc
              JOIN project p ON p.id = mc.project_id
              WHERE mc.chat_session_id = cs.id
                AND mc.workspace_id = cs.workspace_id
                AND p.archived_at IS NULL
                AND mc.lead_agent_id = t.agent_id
          )
      )
      AND NOT EXISTS (
          SELECT 1 FROM chat_message m
          WHERE t.autopilot_run_id IS NULL AND m.task_id = COALESCE(t.chat_input_task_id, s.task_id)
            AND m.role = 'user' AND m.message_kind = 'project_checkin'
      )
    ORDER BY s.created_at, s.message_id
    LIMIT 1 FOR UPDATE OF s SKIP LOCKED
), claimed AS (
    UPDATE chat_task_supplement s SET status = 'delivering'
    FROM next WHERE s.message_id = next.message_id RETURNING s.*
)
SELECT claimed.message_id, claimed.chat_session_id, m.content, m.quoted_message_id,
    COALESCE(NULLIF(btrim(u.name), ''), 'a user')::text AS author_name
FROM claimed JOIN chat_message m ON m.id = claimed.message_id
LEFT JOIN "user" u ON u.id = claimed.author_id;

-- name: AckChatTaskSupplement :one
UPDATE chat_task_supplement SET status = 'delivered'
WHERE task_id = @task_id AND message_id = @message_id AND status IN ('delivering', 'delivered')
RETURNING *;

-- name: LockUndeliveredChatTaskSupplements :many
SELECT s.* FROM chat_task_supplement s
WHERE s.task_id = @task_id AND s.status IN ('pending', 'delivering')
ORDER BY s.created_at, s.message_id FOR UPDATE;

-- name: RequeueChatTaskSupplement :exec
WITH moved AS (
    UPDATE chat_task_supplement SET status = 'requeued'
    WHERE message_id = @message_id AND status IN ('pending', 'delivering')
    RETURNING message_id
)
UPDATE chat_message SET task_id = @next_task_id
WHERE id IN (SELECT message_id FROM moved);

-- name: RetainChatTaskSupplementsForRetry :exec
-- Retire delivery into the failed attempt. The message stays in the root
-- input batch and reaches the retry as ordinary input, not another steer.
UPDATE chat_task_supplement SET status = 'withdrawn'
WHERE task_id = $1 AND status IN ('pending', 'delivering');

-- name: DeleteChatTaskSupplementsBySession :exec
DELETE FROM chat_task_supplement WHERE chat_session_id = $1;

-- name: HasChatTaskAssistantOutcome :one
SELECT EXISTS (SELECT 1 FROM chat_message WHERE task_id = $1 AND role = 'assistant');

-- name: ListChatGuidanceInProviderSession :many
SELECT s.message_id FROM chat_task_supplement s
JOIN agent_task_queue t ON t.id = s.task_id
WHERE s.workspace_id = @workspace_id AND s.message_id = ANY(@message_ids::uuid[])
  AND s.status = 'delivered'
  AND t.session_id = @session_id AND t.runtime_id = @runtime_id;

-- name: ListChatGuidanceDeliveredByOtherAgent :many
SELECT DISTINCT s.message_id FROM chat_task_supplement s
JOIN agent_task_queue t ON t.id = s.task_id
WHERE s.workspace_id = @workspace_id
  AND s.message_id = ANY(@message_ids::uuid[])
  AND s.status = 'delivered'
  AND t.agent_id <> @agent_id;

-- name: DeleteChatTaskSupplementsByWorkspace :exec
DELETE FROM chat_task_supplement WHERE workspace_id = $1;

-- name: DeleteChatSupplementCapabilitiesBySession :exec
DELETE FROM task_supplement_capability
WHERE task_id IN (SELECT id FROM agent_task_queue WHERE chat_session_id = $1);

-- name: WithdrawChatTaskSupplementsByRuntime :exec
UPDATE chat_task_supplement SET status = 'withdrawn'
WHERE task_id IN (SELECT id FROM agent_task_queue WHERE runtime_id = $1)
  AND status IN ('pending', 'delivering');

-- name: WithdrawChatTaskSupplementsByTasks :exec
UPDATE chat_task_supplement SET status = 'withdrawn'
WHERE task_id = ANY(@task_ids::uuid[]) AND status IN ('pending', 'delivering');

-- name: WithdrawChatTaskSupplementsByAgent :exec
UPDATE chat_task_supplement SET status = 'withdrawn'
WHERE task_id IN (SELECT id FROM agent_task_queue WHERE agent_id = $1)
  AND status IN ('pending', 'delivering');

-- name: LockRunningChatTasksForSessionByAgent :many
SELECT * FROM agent_task_queue
WHERE chat_session_id = @chat_session_id
  AND agent_id = @agent_id
  AND status IN ('dispatched', 'running', 'waiting_local_directory')
ORDER BY created_at, id
FOR UPDATE;

-- name: LockPendingChatTaskSupplementsByTasks :many
SELECT s.*, m.content AS message_content
FROM chat_task_supplement s
JOIN chat_message m ON m.id = s.message_id
WHERE s.task_id = ANY(@task_ids::uuid[])
  AND s.status = 'pending'
ORDER BY s.created_at, s.message_id
FOR UPDATE OF s;

-- name: WithdrawChatTaskSupplement :exec
UPDATE chat_task_supplement SET status = 'withdrawn'
WHERE message_id = @message_id AND status IN ('pending', 'delivering');

-- name: LockRetainedChatTaskSupplementsForTask :many
SELECT s.* FROM chat_task_supplement s
WHERE s.task_id = @task_id AND s.status = 'withdrawn'
ORDER BY s.created_at, s.message_id
FOR UPDATE;

-- name: RequeueRetainedChatTaskSupplement :exec
WITH moved AS (
    UPDATE chat_task_supplement SET status = 'requeued'
    WHERE message_id = @message_id AND status = 'withdrawn'
    RETURNING message_id
)
UPDATE chat_message SET task_id = @next_task_id
WHERE id IN (SELECT message_id FROM moved);
