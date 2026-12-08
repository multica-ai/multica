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
-- first, for the max-silence and stale-wakeup sweeper. Uses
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

-- name: IssueHasActiveWork :one
-- Reports whether an issue still has in-flight autonomous work (MUL-10815):
--   1. Another active task on this issue:
--      - running / waiting_local_directory always count;
--      - queued / dispatched / deferred count only while the target runtime is
--        online (offline runtimes must not block settlement indefinitely).
--   2. An unsettled delegated failure recovery outbox comment on this issue.
--   3. An active continuation wakeup on this issue:
--      - enabled one-shot user/agent wakeup with an unexpired expires_at
--        (e.g. --until-pr checks), excluding continuous/recurring rules and
--        stale wakeups without expires_at;
--      - enabled child_done system rule while at least one non-terminal child
--        issue has an active task;
--      - enabled blockers_done system rule while at least one open blocker
--        issue has an active task.
SELECT (
    EXISTS (
        SELECT 1
        FROM agent_task_queue t
        LEFT JOIN agent_runtime r ON r.id = t.runtime_id
        WHERE t.issue_id = @issue_id::uuid
          AND (sqlc.narg('exclude_task_id')::uuid IS NULL OR t.id <> sqlc.narg('exclude_task_id')::uuid)
          AND (
              t.status IN ('running', 'waiting_local_directory')
              OR (
                  t.status IN ('queued', 'dispatched', 'deferred')
                  AND (t.runtime_id IS NULL OR r.status = 'online')
              )
          )
    )
    OR EXISTS (
        SELECT 1
        FROM comment c
        WHERE c.issue_id = @issue_id::uuid
          AND c.author_type = 'system'
          AND c.type = 'progress_update'
          AND c.source_task_id IS NOT NULL
          AND c.recovery_settled_at IS NULL
          AND c.deleted_at IS NULL
    )
    OR EXISTS (
        SELECT 1
        FROM issue_wakeup w
        WHERE w.issue_id = @issue_id::uuid
          AND w.enabled
          AND (
              (
                  w.system_rule IS NULL
                  AND w.mode = 'once'
                  AND w.expires_at IS NOT NULL
                  AND w.expires_at > now()
              )
              OR (
                  w.system_rule = 'child_done'
                  AND EXISTS (
                      SELECT 1
                      FROM issue child
                      JOIN agent_task_queue ct ON ct.issue_id = child.id
                      LEFT JOIN agent_runtime cr ON cr.id = ct.runtime_id
                      WHERE child.parent_issue_id = @issue_id::uuid
                        AND child.workspace_id = w.workspace_id
                        AND child.status NOT IN ('done', 'cancelled')
                        AND NOT EXISTS (
                            SELECT 1 FROM issue_status s
                            WHERE s.workspace_id = child.workspace_id
                              AND s.key = child.status
                              AND s.category IN ('done', 'closed')
                        )
                        AND (
                            ct.status IN ('running', 'waiting_local_directory')
                            OR (
                                ct.status IN ('queued', 'dispatched', 'deferred')
                                AND (ct.runtime_id IS NULL OR cr.status = 'online')
                            )
                        )
                  )
              )
              OR (
                  w.system_rule = 'blockers_done'
                  AND EXISTS (
                      SELECT 1
                      FROM effective_issue_blocker b
                      JOIN issue blocker ON blocker.id = b.blocker_issue_id AND blocker.workspace_id = b.workspace_id
                      JOIN agent_task_queue bt ON bt.issue_id = blocker.id
                      LEFT JOIN agent_runtime br ON br.id = bt.runtime_id
                      WHERE b.workspace_id = w.workspace_id
                        AND b.issue_id = w.issue_id
                        AND blocker.status NOT IN ('done', 'cancelled')
                        AND NOT EXISTS (
                            SELECT 1 FROM issue_status s
                            WHERE s.workspace_id = blocker.workspace_id
                              AND s.key = blocker.status
                              AND s.category IN ('done', 'closed')
                        )
                        AND (
                            bt.status IN ('running', 'waiting_local_directory')
                            OR (
                                bt.status IN ('queued', 'dispatched', 'deferred')
                                AND (bt.runtime_id IS NULL OR br.status = 'online')
                            )
                        )
                  )
              )
          )
    )
)::boolean AS has_active_work;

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
