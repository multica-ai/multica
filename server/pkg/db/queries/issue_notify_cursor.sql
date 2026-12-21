-- name: LockIssueNotifyCursor :exec
-- Serializes turn-settlement decisions for one issue inside the caller's
-- transaction so concurrent task completions cannot settle the same comment
-- twice (MUL-10815).
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg('issue_id')::uuid::text || ':issue_notify_settle', 0));

-- name: GetIssueNotifyCursor :one
SELECT * FROM issue_notify_cursor
WHERE issue_id = @issue_id;

-- name: RecordPendingAgentComment :exec
-- Records an agent comment awaiting turn settlement. Preserves the earliest
-- pending_since of the current work cycle so the max-silence sweeper counts
-- from the first unsettled deliverable, and never re-pends a comment that was
-- already settled.
INSERT INTO issue_notify_cursor (issue_id, workspace_id, pending_since, pending_comment_id, updated_at)
VALUES (@issue_id, @workspace_id, now(), @comment_id, now())
ON CONFLICT (issue_id) DO UPDATE
SET workspace_id = EXCLUDED.workspace_id,
    pending_since = CASE
        WHEN issue_notify_cursor.last_settled_comment_id IS NOT DISTINCT FROM EXCLUDED.pending_comment_id
            THEN issue_notify_cursor.pending_since
        ELSE COALESCE(issue_notify_cursor.pending_since, EXCLUDED.pending_since)
    END,
    pending_comment_id = CASE
        WHEN issue_notify_cursor.last_settled_comment_id IS NOT DISTINCT FROM EXCLUDED.pending_comment_id
            THEN issue_notify_cursor.pending_comment_id
        ELSE EXCLUDED.pending_comment_id
    END,
    updated_at = now();

-- name: MarkIssueCommentSettled :exec
-- Advances the issue's settled cursor past @comment_id and clears any pending
-- deliverable so later completions or sweeper ticks do not re-deliver it.
INSERT INTO issue_notify_cursor (issue_id, workspace_id, last_settled_comment_id, settled_at, pending_since, pending_comment_id, updated_at)
VALUES (@issue_id, @workspace_id, @comment_id, now(), NULL, NULL, now())
ON CONFLICT (issue_id) DO UPDATE
SET workspace_id = EXCLUDED.workspace_id,
    last_settled_comment_id = EXCLUDED.last_settled_comment_id,
    settled_at = EXCLUDED.settled_at,
    pending_since = NULL,
    pending_comment_id = NULL,
    updated_at = now();

-- name: ClearPendingIssueNotify :exec
UPDATE issue_notify_cursor
SET pending_since = NULL,
    pending_comment_id = NULL,
    updated_at = now()
WHERE issue_id = @issue_id;

-- name: ListPendingIssueNotifyCursors :many
-- Keyset-paged scan of issues holding an unsettled agent comment, oldest
-- first, for the idle-turn self-healing sweeper. Uses
-- idx_issue_notify_cursor_pending_since.
SELECT issue_id, workspace_id, pending_comment_id, pending_since
FROM issue_notify_cursor
WHERE pending_since IS NOT NULL
  AND (
      sqlc.narg('after_pending_since')::timestamptz IS NULL
      OR (pending_since, issue_id) > (sqlc.narg('after_pending_since')::timestamptz, sqlc.narg('after_issue_id')::uuid)
  )
ORDER BY pending_since ASC, issue_id ASC
LIMIT @row_limit;

-- name: GetIssueNotifySweepState :one
-- Loads the persisted keyset scan position for issue_notify_sweep so large
-- backlogs of waiting issues resume across ticks and replicas without starving
-- newer idle issues (MUL-11687).
SELECT after_pending_since, after_issue_id
FROM issue_notify_sweep_state
WHERE singleton;

-- name: SaveIssueNotifySweepState :exec
INSERT INTO issue_notify_sweep_state (singleton, after_pending_since, after_issue_id, updated_at)
VALUES (TRUE, sqlc.narg('after_pending_since')::timestamptz, sqlc.narg('after_issue_id')::uuid, now())
ON CONFLICT (singleton) DO UPDATE
SET after_pending_since = EXCLUDED.after_pending_since,
    after_issue_id = EXCLUDED.after_issue_id,
    updated_at = now();

-- name: IssueHasActiveWork :one
-- Reports whether an issue still has in-flight autonomous work (MUL-10815, MUL-11687):
--   1. Another active task on this issue:
--      - running / waiting_local_directory always count;
--      - queued / dispatched / deferred count only while the target runtime is
--        online (offline runtimes must not block settlement indefinitely).
--   2. An active continuation wakeup on this issue:
--      - enabled one-shot user/agent wakeup with an unexpired expires_at
--        (e.g. --until-pr checks --expires-in 2h);
--      - enabled one-shot scheduled time wakeup (kind='at', which forbids
--        expires_at) whose next_fire_at is still in the future;
--      - enabled agent-created one-shot platform condition wakeup (--until-*)
--        without expires_at, tracking the rule's actual enabled/expiry
--        lifecycle in lockstep with ListDueWakeups;
--      - enabled child_done system rule while at least one non-terminal child
--        issue has an active task or active continuation wakeup;
--      - enabled blockers_done system rule while at least one open blocker
--        issue has an active task or active continuation wakeup.
-- Delegated failure recovery is not a separate condition: a dispatched
-- recovery is a leader task (condition 1), and a recovery signal that was
-- never dispatched must not hold settlement (MUL-10967).
--
-- The statement does not read agent_runtime (MUL-11289). Heartbeats rewrite
-- that table continuously, so autovacuum analyzes and vacuums it far more often
-- than the other tables here, and each pass invalidates every cached plan that
-- references it. This statement is expensive to plan, so it leaves the runtime
-- check to the caller instead:
--   - definitely_active: work that counts whatever its runtime's status;
--   - pending_runtime_ids: runtimes of the queued / dispatched / deferred tasks
--     that count only while their runtime is online; empty when
--     definitely_active is true.
-- The issue has active work when definitely_active is true or
-- AnyAgentRuntimeOnline reports one of pending_runtime_ids online.
WITH work AS (
    SELECT t.status, t.runtime_id
    FROM agent_task_queue t
    WHERE t.issue_id = @issue_id::uuid
      AND (sqlc.narg('exclude_task_id')::uuid IS NULL OR t.id <> sqlc.narg('exclude_task_id')::uuid)
      AND t.status IN ('running', 'waiting_local_directory', 'queued', 'dispatched', 'deferred')
    UNION ALL
    -- The issue has at most one wakeup per system rule
    -- (issue_wakeup_system_rule_idx), and a scalar workspace_id lets the
    -- planner use it as an index key on both branches below.
    SELECT ct.status, ct.runtime_id
    FROM issue child
    JOIN agent_task_queue ct ON ct.issue_id = child.id
    WHERE child.parent_issue_id = @issue_id::uuid
      AND child.workspace_id = (
          SELECT w.workspace_id FROM issue_wakeup w
          WHERE w.issue_id = @issue_id::uuid AND w.enabled AND w.system_rule = 'child_done'
      )
      AND child.status NOT IN ('done', 'cancelled')
      AND NOT EXISTS (
          SELECT 1 FROM issue_status s
          WHERE s.workspace_id = child.workspace_id
            AND s.key = child.status
            AND s.category IN ('done', 'closed')
      )
      AND ct.status IN ('running', 'waiting_local_directory', 'queued', 'dispatched', 'deferred')
    UNION ALL
    SELECT bt.status, bt.runtime_id
    FROM effective_issue_blocker b
    JOIN issue blocker ON blocker.id = b.blocker_issue_id AND blocker.workspace_id = b.workspace_id
    JOIN agent_task_queue bt ON bt.issue_id = blocker.id
    WHERE b.issue_id = @issue_id::uuid
      AND b.workspace_id = (
          SELECT w.workspace_id FROM issue_wakeup w
          WHERE w.issue_id = @issue_id::uuid AND w.enabled AND w.system_rule = 'blockers_done'
      )
      AND blocker.status NOT IN ('done', 'cancelled')
      AND NOT EXISTS (
          SELECT 1 FROM issue_status s
          WHERE s.workspace_id = blocker.workspace_id
            AND s.key = blocker.status
            AND s.category IN ('done', 'closed')
      )
      AND bt.status IN ('running', 'waiting_local_directory', 'queued', 'dispatched', 'deferred')
),
-- MATERIALIZED keeps the check in one place, so the two references below
-- evaluate it once.
def AS MATERIALIZED (
    SELECT (
        EXISTS (
            SELECT 1 FROM work
            WHERE work.status IN ('running', 'waiting_local_directory')
               OR work.runtime_id IS NULL
        )
        OR EXISTS (
            SELECT 1
            FROM issue_wakeup w
            WHERE w.issue_id = @issue_id::uuid
              AND w.enabled
              AND w.system_rule IS NULL
              AND w.mode = 'once'
              AND (
                  (w.expires_at IS NOT NULL AND w.expires_at > now())
                  OR (w.kind = 'at' AND w.next_fire_at IS NOT NULL AND w.next_fire_at > now())
                  OR (w.kind = 'event' AND w.condition IS NOT NULL AND w.expires_at IS NULL AND w.source_task_id IS NOT NULL)
              )
        )
        OR EXISTS (
            SELECT 1
            FROM issue child
            JOIN issue_wakeup cw ON cw.issue_id = child.id AND cw.workspace_id = child.workspace_id
            WHERE child.parent_issue_id = @issue_id::uuid
              AND child.workspace_id = (
                  SELECT w.workspace_id FROM issue_wakeup w
                  WHERE w.issue_id = @issue_id::uuid AND w.enabled AND w.system_rule = 'child_done'
              )
              AND child.status NOT IN ('done', 'cancelled')
              AND NOT EXISTS (
                  SELECT 1 FROM issue_status s
                  WHERE s.workspace_id = child.workspace_id
                    AND s.key = child.status
                    AND s.category IN ('done', 'closed')
              )
              AND cw.enabled
              AND cw.system_rule IS NULL
              AND cw.mode = 'once'
              AND (
                  (cw.expires_at IS NOT NULL AND cw.expires_at > now())
                  OR (cw.kind = 'at' AND cw.next_fire_at IS NOT NULL AND cw.next_fire_at > now())
                  OR (cw.kind = 'event' AND cw.condition IS NOT NULL AND cw.expires_at IS NULL AND cw.source_task_id IS NOT NULL)
              )
        )
        OR EXISTS (
            SELECT 1
            FROM effective_issue_blocker b
            JOIN issue blocker ON blocker.id = b.blocker_issue_id AND blocker.workspace_id = b.workspace_id
            JOIN issue_wakeup bw ON bw.issue_id = blocker.id AND bw.workspace_id = blocker.workspace_id
            WHERE b.issue_id = @issue_id::uuid
              AND b.workspace_id = (
                  SELECT w.workspace_id FROM issue_wakeup w
                  WHERE w.issue_id = @issue_id::uuid AND w.enabled AND w.system_rule = 'blockers_done'
              )
              AND blocker.status NOT IN ('done', 'cancelled')
              AND NOT EXISTS (
                  SELECT 1 FROM issue_status s
                  WHERE s.workspace_id = blocker.workspace_id
                    AND s.key = blocker.status
                    AND s.category IN ('done', 'closed')
              )
              AND bw.enabled
              AND bw.system_rule IS NULL
              AND bw.mode = 'once'
              AND (
                  (bw.expires_at IS NOT NULL AND bw.expires_at > now())
                  OR (bw.kind = 'at' AND bw.next_fire_at IS NOT NULL AND bw.next_fire_at > now())
                  OR (bw.kind = 'event' AND bw.condition IS NOT NULL AND bw.expires_at IS NULL AND bw.source_task_id IS NOT NULL)
              )
        )
    ) AS active
)
-- Once some work is definitely active, the EXISTS above has stopped reading
-- work; skipping the runtime list keeps the rest of it unread.
SELECT
    def.active::boolean AS definitely_active,
    CASE
        WHEN def.active THEN '{}'::uuid[]
        ELSE ARRAY(
            SELECT DISTINCT work.runtime_id FROM work
            WHERE work.status IN ('queued', 'dispatched', 'deferred')
              AND work.runtime_id IS NOT NULL
        )
    END::uuid[] AS pending_runtime_ids
FROM def;

-- name: AnyAgentRuntimeOnline :one
-- Second step of IssueHasActiveWork: a primary-key lookup, cheap to plan again
-- after each autovacuum pass on agent_runtime.
SELECT EXISTS (
    SELECT 1 FROM agent_runtime
    WHERE id = ANY(@ids::uuid[])
      AND status = 'online'
)::boolean AS any_online;

-- name: TaskHasActiveDelegatedRecovery :one
-- Reports whether @task_id's terminal failure has an unsettled delegated
-- failure recovery outbox comment (the coordinator/squad leader is taking
-- over recovery, so the user does not need an intermediate failure alert).
SELECT EXISTS (
    SELECT 1
    FROM comment c
    WHERE c.source_task_id = @task_id::uuid
      AND c.author_type = 'system'
      AND c.type = 'progress_update'
      AND c.recovery_settled_at IS NULL
      AND c.deleted_at IS NULL
)::boolean AS has_recovery;

-- name: LatestLiveAgentCommentForTask :one
-- Finds the newest live, non-system comment posted by @task_id on @issue_id.
SELECT *
FROM comment
WHERE issue_id = @issue_id::uuid
  AND workspace_id = @workspace_id::uuid
  AND source_task_id = @task_id::uuid
  AND author_type = 'agent'
  AND type <> 'system'
  AND deleted_at IS NULL
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: ListAbortedTasksForIssue :many
-- Lists recent terminally failed/cancelled tasks on @issue_id so turn
-- settlement can check inside the advisory lock whether the pending comment's
-- own task chain ended in failure or cancellation without conflating unrelated
-- parallel tracks on the same issue. Failed attempts that spawned an automatic
-- retry (retry_of_task_id) are intermediate attempts whose outcome is decided
-- by the retry chain's final task (MUL-11687).
SELECT t.*
FROM agent_task_queue t
WHERE t.issue_id = @issue_id::uuid
  AND t.status IN ('failed', 'cancelled')
  AND NOT (
      t.status = 'failed'
      AND EXISTS (
          SELECT 1
          FROM agent_task_queue r
          WHERE r.issue_id = t.issue_id
            AND r.retry_of_task_id = t.id
      )
  )
ORDER BY COALESCE(t.completed_at, t.created_at) DESC, t.id DESC
LIMIT 50;

-- name: TaskHasRetryAttempt :one
-- Reports whether @task_id spawned an automatic retry attempt on @issue_id.
SELECT EXISTS (
    SELECT 1
    FROM agent_task_queue r
    WHERE r.issue_id = @issue_id::uuid
      AND r.retry_of_task_id = @task_id::uuid
)::boolean AS has_retry;

-- name: ListInFlightRetryTasksForIssue :many
-- Lists non-terminal automatic retry attempts (retry_of_task_id IS NOT NULL)
-- on @issue_id. While a retry belonging to a pending comment's causal chain is
-- still undecided (for example a runtime_offline retry waiting in deferred
-- while its runtime is offline), turn settlement holds the pending deliverable
-- without letting unrelated offline queued tasks block other tracks (MUL-11687).
SELECT t.*
FROM agent_task_queue t
WHERE t.issue_id = @issue_id::uuid
  AND t.retry_of_task_id IS NOT NULL
  AND t.status IN ('queued', 'dispatched', 'deferred', 'running', 'waiting_local_directory')
ORDER BY t.created_at DESC, t.id DESC
LIMIT 50;

-- name: HasTrackedTaskForComment :one
-- Reports whether any live or completed task on @issue_id (other than
-- @exclude_task_id) directly handles @comment_id via trigger_comment_id,
-- delivered_comment_ids, or coalesced_comment_ids (for example a squad leader
-- currently running on or having completed no_action for a worker wrap-up
-- comment). When such a handler exists, cancelling or failing an unlinked run
-- (such as a separate issue-level rerun) does not abort @comment_id
-- (MUL-11687).
SELECT EXISTS (
    SELECT 1
    FROM agent_task_queue
    WHERE issue_id = @issue_id::uuid
      AND id <> @exclude_task_id::uuid
      AND status IN ('queued', 'dispatched', 'deferred', 'running', 'waiting_local_directory', 'completed')
      AND (
          trigger_comment_id = @comment_id::uuid
          OR @comment_id::uuid = ANY(delivered_comment_ids)
          OR @comment_id::uuid = ANY(coalesced_comment_ids)
      )
)::boolean AS has_handler;
