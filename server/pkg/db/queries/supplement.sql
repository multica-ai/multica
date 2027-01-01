-- name: StartAgentTaskWithSupplement :one
-- Starting the task and recording the exact daemon/server capability handshake
-- are one state transition. A missing row is the fail-closed value for old
-- daemons, old servers, unsupported providers and application rollback.
WITH candidate AS MATERIALIZED (
    SELECT t.id, t.issue_id, t.chat_session_id, r.workspace_id, r.provider,
           CASE WHEN t.chat_session_id IS NOT NULL AND t.autopilot_run_id IS NULL
                THEN COALESCE(t.chat_input_task_id, t.id) END AS chat_input_id
    FROM agent_task_queue t
    JOIN agent_runtime r ON r.id = t.runtime_id
    WHERE t.id = @task_id
      AND t.status IN ('dispatched', 'waiting_local_directory')
    FOR UPDATE OF t
), capability AS (
    INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability)
    SELECT id, workspace_id, issue_id, 'task-supplement-v1'
    FROM candidate
    WHERE @enable_task_supplement::boolean
      AND provider IN ('codex', 'claude', 'grok', 'cursor', 'kiro', 'pi', 'antigravity', 'hermes', 'mcode', 'opencode')
      AND (issue_id IS NOT NULL OR chat_session_id IS NOT NULL)
      -- Check-ins are advisory turns, including retries of the original input.
      AND NOT EXISTS (
          SELECT 1 FROM chat_message m
          WHERE m.task_id = candidate.chat_input_id AND m.role = 'user' AND m.message_kind = 'project_checkin'
      )
    ON CONFLICT DO NOTHING
    RETURNING task_id
)
UPDATE agent_task_queue t
SET status = 'running',
    started_at = now(),
    wait_reason = NULL,
    prepare_lease_expires_at = NULL,
    result = CASE WHEN @enable_process_cleanup::boolean AND candidate.provider = 'museapp'
                  THEN COALESCE(t.result, '{}'::jsonb) || '{"process_cleanup_capability":"museapp-process-cleanup-v1"}'::jsonb
                  WHEN @enable_process_cleanup::boolean AND candidate.provider IN ('pi', 'omp')
                  THEN COALESCE(t.result, '{}'::jsonb) || '{"process_cleanup_capability":"pi-process-cleanup-v1"}'::jsonb
                  ELSE t.result END
FROM candidate
WHERE t.id = candidate.id
  -- Reference the data-modifying CTE explicitly: capability persistence and
  -- the returned running row are one indivisible statement.
  AND (SELECT count(*) FROM capability) >= 0
RETURNING t.*;

-- name: CreateTaskSupplement :one
-- Locking the exact task serializes against terminal transitions.
-- Comment creation, explicit task binding and run coverage then
-- commit as one statement: a terminal-race loser creates nothing.
-- The comment is fenced through its issue row, as in CreateComment.
WITH locked_task AS MATERIALIZED (
    SELECT t.id, t.issue_id, t.agent_id, t.trigger_comment_id
    FROM agent_task_queue t
    JOIN agent_runtime r ON r.id = t.runtime_id
    JOIN task_supplement_capability cap ON cap.task_id = t.id
    WHERE t.id = @task_id
      AND t.issue_id = @issue_id
      AND r.workspace_id = @workspace_id
      AND t.status = 'running'
      AND cap.capability = 'task-supplement-v1'
      AND r.provider IN ('codex', 'claude', 'grok', 'cursor', 'kiro', 'pi', 'antigravity', 'hermes', 'mcode', 'opencode')
    FOR UPDATE OF t
), touched_issue AS (
    UPDATE issue i SET
        updated_at = now(),
        revision = revision + 1,
        last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
    FROM locked_task t
    WHERE i.id = t.issue_id AND i.workspace_id = @workspace_id
    RETURNING i.id, i.workspace_id, i.revision, i.updated_at, i.last_activity_at
), inserted_comment AS (
    INSERT INTO comment (
        issue_id, workspace_id, author_type, author_id, content, type, parent_id
    )
    SELECT i.id, i.workspace_id, 'member', @author_id, @content, 'comment', t.trigger_comment_id
    FROM touched_issue i
    JOIN locked_task t ON t.issue_id = i.id
    RETURNING *
), cleared_checkin AS (
    UPDATE agent_task_queue t
    SET context = t.context - 'wakeup_checkin'
    FROM locked_task l
    WHERE t.id = l.id AND t.context ? 'wakeup_checkin'
    RETURNING t.id
), inserted_supplement AS (
    INSERT INTO task_supplement (
        task_id, workspace_id, issue_id, comment_id, author_id,
        client_request_id, status
    )
    SELECT t.id, i.workspace_id, i.id, c.id, @author_id,
           @client_request_id,
           'pending'
    FROM locked_task t
    JOIN touched_issue i ON i.id = t.issue_id
    JOIN inserted_comment c ON c.issue_id = i.id
    WHERE (SELECT count(*) FROM cleared_checkin) >= 0
    RETURNING *
)
SELECT c.*, i.revision AS issue_revision,
       i.updated_at AS issue_updated_at, i.last_activity_at AS issue_last_activity_at,
       s.task_id AS supplement_task_id, s.status AS supplement_status,
       s.failure_reason AS supplement_failure_reason,
       s.delivered_at AS supplement_delivered_at
FROM inserted_comment c
JOIN touched_issue i ON i.id = c.issue_id
JOIN inserted_supplement s ON s.comment_id = c.id;

-- name: GetTaskSupplementByRequest :one
SELECT s.*
FROM task_supplement s
WHERE s.task_id = @task_id
  AND s.workspace_id = @workspace_id
  AND s.author_id = @author_id
  AND s.client_request_id = @client_request_id;

-- name: LockTaskForSupplementBind :one
-- Taken in its own statement before BindCommentTaskSupplement, in the same
-- transaction. BindCommentTaskSupplement counts an agent author's earlier
-- bindings; a count inside the locking statement would keep that statement's
-- snapshot across the lock wait, so two binders racing for the last slot
-- would both see the old count. Counting in the next statement sees what the
-- previous lock holder committed.
SELECT id FROM agent_task_queue WHERE id = @task_id FOR UPDATE;

-- name: BindCommentTaskSupplement :one
-- Binds an ordinary comment, already created through the normal comment path,
-- to the exact running turn its author chose. Locking the task serializes
-- against terminal transitions: when that turn ended first nothing is bound —
-- never a later turn of the same agent — and the caller keeps the comment's
-- normal trigger instead. Agent-authored bindings are capped per turn and per
-- authoring agent so two agents cannot keep steering each other; a member's
-- binding is not capped.
WITH locked_task AS MATERIALIZED (
    SELECT t.id, t.issue_id, t.runtime_id
    FROM agent_task_queue t
    JOIN agent_runtime r ON r.id = t.runtime_id
    JOIN task_supplement_capability cap ON cap.task_id = t.id
    WHERE t.id = @task_id
      AND t.issue_id = @issue_id
      AND t.agent_id = @agent_id
      AND r.workspace_id = @workspace_id
      AND t.status = 'running'
      AND (
          sqlc.narg('required_leader_squad_id')::uuid IS NULL
          OR (t.is_leader_task AND t.squad_id = sqlc.narg('required_leader_squad_id')::uuid)
      )
      AND cap.capability = 'task-supplement-v1'
      AND r.provider IN ('codex', 'claude', 'grok', 'cursor', 'kiro', 'pi', 'antigravity', 'hermes', 'mcode', 'opencode')
      AND (@author_type::text <> 'agent' OR (
          (SELECT count(*) FROM task_supplement s
           JOIN comment c ON c.id = s.comment_id
           WHERE s.task_id = t.id AND c.author_type = 'agent') < @max_agent_bindings::int
          AND (SELECT count(*) FROM task_supplement s
               JOIN comment c ON c.id = s.comment_id
               WHERE s.task_id = t.id AND c.author_type = 'agent'
                 AND s.author_id = @author_id) < @max_bindings_per_agent::int
      ))
    FOR UPDATE OF t
), cleared_checkin AS (
    UPDATE agent_task_queue t
    SET context = t.context - 'wakeup_checkin'
    FROM locked_task l
    WHERE t.id = l.id AND t.context ? 'wakeup_checkin'
    RETURNING t.id
), inserted AS (
    INSERT INTO task_supplement (
        task_id, workspace_id, issue_id, comment_id, author_id,
        client_request_id, status
    )
    SELECT t.id, @workspace_id, t.issue_id, @comment_id, @author_id,
           @client_request_id, 'pending'
    FROM locked_task t
    WHERE (SELECT count(*) FROM cleared_checkin) >= 0
    RETURNING *
)
SELECT inserted.*, locked_task.runtime_id
FROM inserted
JOIN locked_task ON locked_task.id = inserted.task_id;

-- name: GetRunningTaskForAgentOnIssue :one
-- The turn a comment sent with steer=true is added to for one recipient. It
-- must still be running AND have negotiated the supplement capability: a turn
-- that cannot take additional input (capabilities: [] at start) is not a steer
-- target. Filtering here — not only in the bind statement — keeps turn
-- discovery consistent with what the bind would decide.
SELECT t.id FROM agent_task_queue t
WHERE t.issue_id = @issue_id AND t.agent_id = @agent_id AND t.status = 'running'
  AND EXISTS (
      SELECT 1 FROM task_supplement_capability cap
      WHERE cap.task_id = t.id AND cap.capability = 'task-supplement-v1'
  )
ORDER BY t.started_at DESC NULLS LAST, t.id DESC
LIMIT 1;

-- name: ListUndeliveredTaskSupplementCommentIDs :many
-- Comments bound to this run that it never read. Completion replays the
-- agent-authored ones as the mention they replaced.
SELECT comment_id FROM task_supplement
WHERE task_id = @task_id AND status <> 'delivered';

-- name: DeleteUndeliveredTaskSupplementForRun :execrows
-- Drops the receipt of an agent comment that completion replayed: the comment
-- is now handled by the follow-up run like any other mention, so no client
-- should offer to resend it.
DELETE FROM task_supplement
WHERE comment_id = @comment_id AND task_id = @task_id AND status <> 'delivered';

-- name: GetTaskSupplementForRun :one
SELECT * FROM task_supplement
WHERE comment_id = @comment_id AND task_id = @task_id AND workspace_id = @workspace_id;

-- name: CommentHasTaskSupplement :one
SELECT EXISTS (
    SELECT 1 FROM task_supplement
    WHERE comment_id = @comment_id AND workspace_id = @workspace_id
) AS bound;

-- name: TaskHasSupplement :one
SELECT EXISTS (
    SELECT 1 FROM task_supplement
    WHERE task_id = @task_id
) AS has_supplement;

-- name: GetTaskSupplementCapability :one
SELECT * FROM task_supplement_capability WHERE task_id = @task_id;

-- name: ListTaskSupplementsByCommentIDs :many
-- One comment may steer several runs; receipts carry the run's agent so a
-- client can say whose turn received it. While a missed comment is accepted
-- input for the agent's next run it has no failed receipt to act on; a refused
-- hand-off drops the obligation, and the receipt shows again.
SELECT s.*, t.agent_id
FROM task_supplement s
LEFT JOIN agent_task_queue t ON t.id = s.task_id
WHERE s.workspace_id = @workspace_id
  AND s.comment_id = ANY(@comment_ids::uuid[])
  AND NOT (s.status = 'failed' AND s.failure_reason IS NOT DISTINCT FROM 'turn_missed'
           AND EXISTS (
               SELECT 1 FROM comment_delivery_obligation o
               WHERE o.workspace_id = s.workspace_id AND o.comment_id = s.comment_id
                 AND o.agent_id = t.agent_id
           ))
ORDER BY s.created_at, s.task_id;

-- name: ListTaskSupplementCapabilities :many
-- Only a running task's capability means anything to a client, so callers pass
-- running tasks only: this table has a row for nearly every run ever started.
SELECT task_id, capability
FROM task_supplement_capability
WHERE workspace_id = @workspace_id
  AND task_id = ANY(@running_task_ids::uuid[]);

-- name: ListTaskSupplementCommentIDs :many
SELECT task_id, array_agg(comment_id ORDER BY created_at, comment_id)::uuid[] AS comment_ids
FROM task_supplement
WHERE workspace_id = @workspace_id
  AND task_id = ANY(@task_ids::uuid[])
GROUP BY task_id;

-- name: SettleTerminalTaskSupplements :many
-- Application terminal transitions call this in the same transaction as the
-- agent_task_queue update. Re-checking the persisted task status makes an
-- accidental early call a no-op while preserving the task-row -> supplement
-- lock order used by creation and delivery acknowledgement.
--
-- turn_missed records that a completed run provably never read the comment:
-- the daemon never claimed it, or reported a confirmed miss on the first
-- attempt. Everything else is ambiguous. Ordinary steers bind with the comment
-- id as their request id; a supplement sent to one exact run does not, and
-- must never start another.
UPDATE task_supplement AS supplement
SET status = 'failed',
    failure_reason = CASE
        WHEN task.status = 'completed'
         AND supplement.client_request_id = supplement.comment_id
         AND ((supplement.status = 'pending' AND supplement.attempt_count = 0)
              OR (supplement.failure_reason = 'turn_missed' AND supplement.attempt_count = 1))
        THEN 'turn_missed' ELSE 'turn_ended' END,
    updated_at = now()
FROM agent_task_queue AS task
WHERE supplement.task_id = task.id
  AND task.id = ANY(@task_ids::uuid[])
  AND task.status IN ('completed', 'failed', 'cancelled')
  AND supplement.status IN ('pending', 'delivering')
RETURNING supplement.failure_reason;

-- name: HandOffMissedSteers :many
-- Accepts the member comments a completed run missed as input for the same
-- agent's next run, in the transaction that completes the run. No client can
-- then see the run ended while its reply is neither delivered nor accepted.
-- Agent comments keep their own replay in reconcileCommentsOnCompletion.
INSERT INTO comment_delivery_obligation (
    workspace_id, issue_id, comment_id, agent_id, comment_revision, comment_content, input_updated_at,
    actor_type, actor_id, originator_user_id
)
SELECT c.workspace_id, c.issue_id, c.id, t.agent_id, c.revision, c.content, c.updated_at,
       'member', c.author_id, c.author_id
FROM task_supplement s
JOIN agent_task_queue t ON t.id = s.task_id
JOIN comment c ON c.id = s.comment_id AND c.workspace_id = s.workspace_id
WHERE s.task_id = ANY(@task_ids::uuid[])
  AND s.status = 'failed' AND s.failure_reason = 'turn_missed'
  AND c.author_type = 'member' AND c.deleted_at IS NULL
ON CONFLICT (comment_id, agent_id) DO NOTHING
RETURNING workspace_id, comment_id;

-- name: DeleteMissedTaskSupplement :exec
-- A run of the same agent took over the comment this one missed.
DELETE FROM task_supplement s
USING agent_task_queue t
WHERE s.comment_id = @comment_id AND s.workspace_id = @workspace_id
  AND s.status = 'failed' AND s.failure_reason = 'turn_missed'
  AND t.id = s.task_id AND t.agent_id = @agent_id;

-- name: GetTaskSupplementClaimState :one
-- Every running task polls the claim route, and almost every poll finds
-- nothing (MUL-10995). This one read answers both questions the route asks
-- before it writes: may this caller claim for the task, and is there anything
-- to claim. The scope workspace follows ResolveTaskScopeChecked for the two
-- task kinds that can carry supplements: the issue's workspace, else the chat
-- session's. Any other task resolves no scope here, and the handler falls
-- back to the full resolver. has_claimable applies the claim queries' own
-- filters without taking row locks, so a row held by a concurrent claim still
-- counts as claimable.
SELECT atq.status,
       atq.issue_id,
       atq.chat_session_id,
       atq.runtime_id,
       COALESCE(i.workspace_id, cs.workspace_id) AS scope_workspace_id,
       rt.workspace_id AS runtime_workspace_id,
       rt.daemon_id AS runtime_daemon_id,
       rt.owner_id AS runtime_owner_id,
       (atq.status = 'running' AND CASE
           WHEN atq.chat_session_id IS NOT NULL AND atq.issue_id IS NULL THEN
               cs.status = 'active' AND NOT cs.is_project_channel
               AND cs.agent_id = atq.agent_id
               AND (
                   NOT cs.is_project_main
                   OR EXISTS (
                       SELECT 1 FROM project p
                       WHERE p.chat_session_id = cs.id
                         AND p.workspace_id = cs.workspace_id
                         AND p.archived_at IS NULL
                         AND p.lead_agent_id = atq.agent_id
                   )
                   OR EXISTS (
                       SELECT 1 FROM project_member_chat mc
                       JOIN project p ON p.id = mc.project_id
                       WHERE mc.chat_session_id = cs.id
                         AND mc.workspace_id = cs.workspace_id
                         AND p.archived_at IS NULL
                         AND mc.lead_agent_id = atq.agent_id
                   )
               )
               AND EXISTS (
                   SELECT 1 FROM chat_task_supplement s
                   WHERE s.task_id = atq.id AND s.status = 'pending'
                     AND NOT EXISTS (
                         SELECT 1 FROM chat_message m
                         WHERE atq.autopilot_run_id IS NULL AND m.task_id = COALESCE(atq.chat_input_task_id, s.task_id)
                           AND m.role = 'user' AND m.message_kind = 'project_checkin'
                     )
               )
           ELSE EXISTS (
               SELECT 1 FROM task_supplement s
               JOIN task_supplement_capability cap ON cap.task_id = s.task_id
               WHERE s.task_id = atq.id
                 AND s.status = 'pending'
                 AND cap.capability = 'task-supplement-v1'
                 AND (@include_agent_authored::bool OR NOT EXISTS (
                     SELECT 1 FROM comment ac WHERE ac.id = s.comment_id AND ac.author_type = 'agent'
                 ))
           )
       END)::bool AS has_claimable
FROM agent_task_queue atq
LEFT JOIN issue i ON i.id = atq.issue_id
LEFT JOIN chat_session cs ON cs.id = atq.chat_session_id
LEFT JOIN agent_runtime rt ON rt.id = atq.runtime_id
WHERE atq.id = @task_id;

-- name: ClaimNextTaskSupplement :one
WITH next AS MATERIALIZED (
    SELECT s.comment_id, s.task_id
    FROM task_supplement s
    JOIN agent_task_queue t ON t.id = s.task_id
    JOIN task_supplement_capability cap ON cap.task_id = t.id
    WHERE s.task_id = @task_id
      AND s.status = 'pending'
      AND t.status = 'running'
      AND cap.capability = 'task-supplement-v1'
      -- A daemon that cannot present an agent's message as an agent's never
      -- receives one: it stays pending until the turn ends, and completion
      -- replays it as an ordinary mention.
      AND (@include_agent_authored::bool OR NOT EXISTS (
          SELECT 1 FROM comment ac WHERE ac.id = s.comment_id AND ac.author_type = 'agent'
      ))
    ORDER BY s.created_at, s.comment_id
    FOR UPDATE OF s SKIP LOCKED
    LIMIT 1
), claimed AS (
    UPDATE task_supplement s
    SET status = 'delivering',
        attempt_count = attempt_count + 1,
        failure_reason = NULL,
        updated_at = now()
    FROM next
    WHERE s.comment_id = next.comment_id
      AND s.task_id = next.task_id
    RETURNING s.*
)
SELECT claimed.comment_id, claimed.attempt_count, c.content, c.author_type,
       COALESCE(NULLIF(btrim(COALESCE(u.name, a.name)), ''),
                CASE WHEN c.author_type = 'agent' THEN 'an agent' ELSE 'a user' END)::text AS author_name
FROM claimed
JOIN comment c ON c.id = claimed.comment_id
LEFT JOIN "user" u ON u.id = claimed.author_id AND c.author_type = 'member'
LEFT JOIN agent a ON a.id = claimed.author_id AND c.author_type = 'agent';

-- name: AckTaskSupplementDelivered :one
-- The provider can accept input before completion while its HTTP acknowledgement
-- arrives afterward. Serialize with settlement and preserve that successful write.
WITH task AS MATERIALIZED (
    SELECT id FROM agent_task_queue WHERE id = @task_id FOR UPDATE
)
UPDATE task_supplement s
SET status = 'delivered',
    delivered_at = COALESCE(delivered_at, now()),
    failure_reason = NULL,
    updated_at = now()
FROM task t
WHERE s.task_id = t.id
  AND s.comment_id = @comment_id
  AND (s.status IN ('delivering', 'delivered')
       OR (s.status = 'failed' AND s.failure_reason = 'turn_ended' AND s.attempt_count > 0))
RETURNING s.*;

-- name: AckTaskSupplementFailed :one
-- A confirmed miss stays in flight until the run ends, which decides whether
-- the comment is handed to a follow-up or offered for a manual resend.
UPDATE task_supplement
SET status = CASE WHEN sqlc.narg('failure_reason')::text = 'turn_missed' THEN 'delivering' ELSE 'failed' END,
    failure_reason = sqlc.narg('failure_reason')::text,
    updated_at = now()
WHERE task_id = @task_id
  AND comment_id = @comment_id
  AND status = 'delivering'
RETURNING *;

-- name: RetryTaskSupplement :one
WITH comment AS MATERIALIZED (
    SELECT id FROM comment
    WHERE id = @comment_id AND workspace_id = @workspace_id AND deleted_at IS NULL
    FOR UPDATE
), active_task AS MATERIALIZED (
    SELECT agent_task_queue.id FROM agent_task_queue
    WHERE agent_task_queue.id = @task_id
      AND agent_task_queue.issue_id = @issue_id
      AND agent_task_queue.status = 'running'
      AND EXISTS (SELECT 1 FROM comment)
      AND EXISTS (
          SELECT 1 FROM task_supplement_capability cap
          WHERE cap.task_id = agent_task_queue.id
            AND cap.capability = 'task-supplement-v1'
      )
    FOR UPDATE OF agent_task_queue
)
UPDATE task_supplement s
SET status = 'pending',
    failure_reason = NULL,
    updated_at = now()
FROM active_task t
WHERE s.task_id = t.id
  AND s.comment_id = @comment_id
  AND s.workspace_id = @workspace_id
  AND s.status = 'failed'
RETURNING s.*;

-- name: LockTaskSupplementsByComment :many
SELECT * FROM task_supplement
WHERE comment_id = @comment_id AND workspace_id = @workspace_id
FOR UPDATE;

-- name: DeleteTaskSupplementByComment :exec
DELETE FROM task_supplement
WHERE comment_id = @comment_id AND workspace_id = @workspace_id;

-- name: ListUnansweredSteeredMemberComments :many
-- Member guidance delivered to one run after which that run posted no comment
-- at all. A member comment that steers a running turn is bound to the turn and
-- is skipped by completion reconciliation (ListReconcilableCommentsForIssueSince),
-- on the assumption that the turn answers it. When the guidance lands while the
-- agent is only writing its final answer, the turn can end without acting on
-- it and without replying, so nothing answers the member. Completion replays
-- these like an ordinary reply. A receipt without delivered_at cannot be
-- ordered against the run's comments and is left alone.
SELECT c.* FROM comment c
JOIN task_supplement s
  ON s.comment_id = c.id
 AND s.task_id = @task_id
 AND s.workspace_id = c.workspace_id
WHERE c.issue_id = @issue_id
  AND c.author_type = 'member'
  AND c.deleted_at IS NULL
  AND s.status = 'delivered'
  AND s.delivered_at IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM comment answered
      WHERE answered.issue_id = c.issue_id
        AND answered.source_task_id = s.task_id
        AND answered.author_type = 'agent'
        AND answered.deleted_at IS NULL
        AND answered.created_at >= s.delivered_at
  )
ORDER BY c.created_at ASC, c.id ASC;
