-- name: LockIssueNotifyCursor :exec
-- Serializes report settlement for one issue inside the caller's transaction so
-- concurrent task completions cannot deliver the same comment twice (MUL-10815).
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg('issue_id')::uuid::text || ':issue_notify_settle', 0));

-- name: LockIssueForReports :one
-- Taken before any pending report of the issue is touched: the workspace, then
-- the issue, the order CreateInboxItem locks them in. Deleting an issue locks it
-- first and clears its reports afterwards, so taking them the other way round
-- could deadlock with it. No row when the issue is gone.
SELECT title, status FROM issue
WHERE issue.id = @issue_id::uuid
  AND EXISTS (SELECT 1 FROM workspace WHERE workspace.id = issue.workspace_id FOR KEY SHARE)
FOR KEY SHARE OF issue;

-- name: GetTaskRequest :one
-- The request a run works on, named by the run that started it on this issue:
-- follow retries, agent handoffs and wakeups back until a run that no other run
-- on this issue led to (MUL-12028). One comment that addresses two
-- agents starts two requests; a squad's whole chain is one. A run that another
-- issue's run led to starts its own request here.
-- A run only ever points at an older one, so the walk cannot cycle; the depth
-- limit bounds an agent that keeps scheduling its own next wakeup. Past it, two
-- runs of one chain may count as separate requests: a report arrives earlier,
-- never not at all.
WITH RECURSIVE lineage AS (
    SELECT t.id, 0 AS depth
    FROM agent_task_queue t
    WHERE t.id = @task_id::uuid
    UNION ALL
    SELECT parent.id, l.depth + 1
    FROM lineage l
    JOIN agent_task_queue t ON t.id = l.id
    JOIN agent_task_queue parent
      ON parent.id = COALESCE(
             t.retry_of_task_id, t.delegated_from_task_id,
             (SELECT c.source_task_id FROM comment c WHERE c.id = t.trigger_comment_id))
     AND parent.issue_id = t.issue_id
    WHERE l.depth < 256
)
SELECT id FROM lineage ORDER BY depth DESC LIMIT 1;

-- name: ListRequestRuns :many
-- The runs that decide whether this issue's requests are finished, each with
-- the request it belongs to (the same walk as GetTaskRequest):
--   * unfinished runs;
--   * runs that ended at or after @since, the oldest pending report. A failed
--     attempt with an automatic retry is left out: the retry answers for it;
--   * @handled_task_id, the run whose end is being handled.
-- Reading both in one statement gives them one snapshot, so a retry moving from
-- deferred to failed cannot slip between two reads (MUL-11687).
-- Wakeups are not work: an agent that stopped to wait has finished for now, so
-- its report is delivered (MUL-12028).
-- agent_runtime is left out because its heartbeats invalidate every cached plan
-- that reads it (MUL-11289); ListOnlineRuntimeIDs answers for queued runs.
WITH RECURSIVE run AS (
    SELECT t.id, t.status, t.runtime_id, t.retry_of_task_id,
           GREATEST(t.started_at, t.created_at) AS began_at,
           COALESCE(t.completed_at, t.created_at) AS ended_at
    FROM agent_task_queue t
    WHERE t.issue_id = @issue_id::uuid
      AND (
          t.id = sqlc.narg('handled_task_id')::uuid
          OR t.status IN ('running', 'waiting_local_directory', 'queued', 'dispatched', 'deferred')
          OR (
              t.status IN ('completed', 'failed', 'cancelled')
              AND COALESCE(t.completed_at, t.created_at) >= @since::timestamptz
              AND NOT (t.status = 'failed' AND EXISTS (
                  SELECT 1 FROM agent_task_queue r
                  WHERE r.issue_id = t.issue_id AND r.retry_of_task_id = t.id
              ))
          )
      )
), lineage AS (
    SELECT run.id AS run_id, run.id AS node_id, 0 AS depth FROM run
    UNION ALL
    SELECT l.run_id, parent.id, l.depth + 1
    FROM lineage l
    JOIN agent_task_queue t ON t.id = l.node_id
    JOIN agent_task_queue parent
      ON parent.id = COALESCE(
             t.retry_of_task_id, t.delegated_from_task_id,
             (SELECT c.source_task_id FROM comment c WHERE c.id = t.trigger_comment_id))
     AND parent.issue_id = t.issue_id
    WHERE l.depth < 256
)
SELECT DISTINCT ON (l.run_id)
    run.id, run.status, run.runtime_id,
    (run.retry_of_task_id IS NOT NULL)::boolean AS is_retry,
    run.began_at::timestamptz AS began_at,
    run.ended_at::timestamptz AS ended_at,
    l.node_id AS request_task_id
FROM lineage l
JOIN run ON run.id = l.run_id
ORDER BY l.run_id, l.depth DESC;

-- name: ListTaskRequestTimes :many
-- When a member last asked for the work each of @task_ids does. Walks back like
-- GetTaskRequest, but stops at the nearest run a member started or reran. An
-- automatic retry copies its source's attribution and continues that source,
-- until a newer comment is folded into it while it is queued: from then on it
-- works on what that comment asks, and its attribution says who asked. No row
-- when no member asked on this issue, or when it was someone other than the
-- task's own originator.
WITH RECURSIVE lineage AS (
    SELECT t.id AS task_id, t.originator_user_id, t.id AS node_id, 0 AS depth
    FROM agent_task_queue t
    WHERE t.id = ANY(@task_ids::uuid[])
    UNION ALL
    SELECT l.task_id, l.originator_user_id, parent.id, l.depth + 1
    FROM lineage l
    JOIN agent_task_queue t ON t.id = l.node_id
    LEFT JOIN comment c ON c.id = t.trigger_comment_id
    CROSS JOIN LATERAL (
        SELECT CASE WHEN c.created_at > t.created_at THEN NULL ELSE t.retry_of_task_id END AS task_id
    ) retried
    JOIN agent_task_queue parent
      ON parent.id = COALESCE(retried.task_id, t.delegated_from_task_id, c.source_task_id)
     AND parent.issue_id = t.issue_id
    WHERE l.depth < 256
      AND (t.originator_source IS DISTINCT FROM 'direct_human' OR retried.task_id IS NOT NULL)
), last_node AS (
    SELECT DISTINCT ON (task_id) task_id, originator_user_id, node_id
    FROM lineage
    ORDER BY task_id, depth DESC
)
SELECT last_node.task_id, GREATEST(request.created_at, c.created_at)::timestamptz AS requested_at
FROM last_node
JOIN agent_task_queue request ON request.id = last_node.node_id
LEFT JOIN comment c ON c.id = request.trigger_comment_id
WHERE request.originator_source = 'direct_human'
  AND request.originator_user_id = last_node.originator_user_id
  AND (request.retry_of_task_id IS NULL OR c.created_at > request.created_at);

-- name: ListOnlineRuntimeIDs :many
-- Second step of ListRequestRuns: a primary-key lookup, cheap to plan again
-- after each autovacuum pass on agent_runtime.
SELECT id FROM agent_runtime
WHERE id = ANY(@ids::uuid[])
  AND status = 'online';

-- name: SupersedePendingReports :many
-- A newer comment in a request replaces the report that was waiting, so a
-- handoff chain delivers only its last word. One run answering two people's
-- comments (or two of one person's) separately keeps both answers. A reply that
-- nobody was told about yet stays: it may mention someone. A final reply
-- the platform posts for a run that had already ended when the waiting comment
-- was written is no newer than it, and keeps both too.
-- @run_ids are the runs of the request to look at. Reading their comments,
-- instead of the events that announced them, also finds one that a server from
-- before issue_pending_report handled.
DELETE FROM issue_pending_report r
USING comment waiting
WHERE r.issue_id = @issue_id::uuid
  AND r.request_task_id = @request_task_id::uuid
  AND r.owed_by_task_id IS NULL
  AND waiting.id = r.comment_id
  AND EXISTS (
      SELECT 1 FROM comment later
      WHERE later.issue_id = r.issue_id
        AND (later.created_at, later.id) > (waiting.created_at, waiting.id)
        AND later.source_task_id = ANY(@run_ids::uuid[])
        AND later.author_type = 'agent'
        AND later.type <> 'system'
        AND later.deleted_at IS NULL
        AND NOT COALESCE(
            waiting.source_task_id = later.source_task_id
            AND waiting.parent_id <> later.parent_id
            AND EXISTS (SELECT 1 FROM comment p WHERE p.id = waiting.parent_id AND p.author_type = 'member')
            AND EXISTS (SELECT 1 FROM comment p WHERE p.id = later.parent_id AND p.author_type = 'member'),
            FALSE
        )
        AND NOT EXISTS (
            SELECT 1 FROM agent_task_queue t
            WHERE t.id = later.source_task_id AND t.completed_at < waiting.created_at
        )
  )
RETURNING r.comment_id;

-- name: InsertPendingReport :exec
INSERT INTO issue_pending_report (issue_id, comment_id, workspace_id, request_task_id, created_at)
VALUES (@issue_id, @comment_id, @workspace_id, @request_task_id, @reported_at)
ON CONFLICT (issue_id, comment_id) DO UPDATE
SET owed_by_task_id = NULL,
    created_at = EXCLUDED.created_at;

-- name: InsertOwedReply :exec
-- Legacy sweepers only understand the one summary named after the run.
-- Keep a recovered post out of their age-based scan while it is owed.
-- InsertPendingReport replaces infinity with the real comment timestamp
-- as soon as its notifications commit.
INSERT INTO issue_pending_report (issue_id, comment_id, workspace_id, request_task_id, owed_by_task_id, created_at)
SELECT issue.id, @comment_id, issue.workspace_id, @request_task_id, sqlc.arg('task_id')::uuid,
       CASE WHEN @recovered::boolean THEN 'infinity'::timestamptz ELSE @completed_at::timestamptz END
FROM issue
WHERE issue.id = @issue_id
ON CONFLICT (issue_id, comment_id) DO NOTHING;

-- name: MarkOwedReplyPosted :one
-- Runs in the transaction that writes the comment, after it: the issue is locked
-- before its reports. No row means that the reply was posted before, even if
-- somebody has deleted it since, and the caller rolls back.
UPDATE issue_pending_report
SET reply_posted = TRUE
WHERE issue_id = @issue_id
  AND comment_id = @comment_id
  AND owed_by_task_id IS NOT NULL
  AND NOT reply_posted
RETURNING request_task_id;

-- name: DropUnpostedReply :execrows
-- Gives up a reservation unless its reply was posted meanwhile.
DELETE FROM issue_pending_report
WHERE issue_id = @issue_id AND comment_id = @comment_id
  AND owed_by_task_id IS NOT NULL AND NOT reply_posted;

-- name: IsCommentTakenUp :one
-- Whether the comment started an agent, or is accepted input that still will.
SELECT (EXISTS (
    SELECT 1 FROM comment_delivery_obligation o WHERE o.comment_id = @comment_id::uuid
) OR EXISTS (
    SELECT 1 FROM agent_task_queue t
    WHERE t.issue_id = @issue_id::uuid
      AND (t.trigger_comment_id = @comment_id
           OR @comment_id = ANY(t.coalesced_comment_ids)
           OR @comment_id = ANY(t.delivered_comment_ids))
))::boolean AS taken_up;

-- name: IsReplyOwed :one
-- Whether a final or recovered reply is still to be posted or handled.
SELECT EXISTS (
    SELECT 1 FROM issue_pending_report
    WHERE workspace_id = @workspace_id AND issue_id = @issue_id
      AND comment_id = @comment_id AND owed_by_task_id IS NOT NULL
);

-- name: ListOverdueReplies :many
-- The server posts and handles a final reply right after the run is marked
-- completed. One still here after a minute failed, or its server stopped.
-- For recovered posts use the run's completion time. If the task has
-- since been collected, handle the posted comment without waiting.
SELECT p.* FROM issue_pending_report p
LEFT JOIN agent_task_queue t ON p.created_at = 'infinity'
    AND t.id = p.owed_by_task_id AND t.issue_id = p.issue_id
WHERE p.owed_by_task_id IS NOT NULL
  AND COALESCE(NULLIF(p.created_at, 'infinity'), t.completed_at, '-infinity') < now() - interval '1 minute'
ORDER BY COALESCE(NULLIF(p.created_at, 'infinity'), t.completed_at) NULLS FIRST, p.comment_id
LIMIT @row_limit;

-- name: ListPendingReports :many
SELECT * FROM issue_pending_report
WHERE issue_id = @issue_id
ORDER BY created_at, comment_id;

-- name: DeletePendingReport :exec
DELETE FROM issue_pending_report
WHERE workspace_id = @workspace_id AND issue_id = @issue_id AND comment_id = @comment_id;

-- name: DeletePendingReportsOfIssue :exec
-- For an issue that is gone. Deleting one clears its reports, but a server from
-- before issue_pending_report does not know them.
DELETE FROM issue_pending_report
WHERE issue_id = @issue_id;

-- name: ListCommentRecipients :many
-- The members who already have a notification for the comment, whether they read
-- or archived it. is_handoff marks one shown live as work in progress, is_result
-- one that delivered the comment as its request's result.
SELECT recipient_id,
       (type = 'new_comment' AND COALESCE(details->>'squad_handoff' = 'true', false))::boolean AS is_handoff,
       (type = 'new_comment' AND COALESCE(details->>'squad_result' = 'true', false))::boolean AS is_result
FROM inbox_item
WHERE issue_id = @issue_id
  AND recipient_type = 'member'
  AND type IN ('new_comment', 'mentioned')
  AND details->>'comment_id' = sqlc.arg('comment_id')::uuid::text;

-- name: MarkHandoffAsResult :exec
-- Turns the live handoff rows of a comment into its request's result, with the
-- details that result carries. The result is news even if the recipient put an
-- agent to work since the handoff, so it does not stay settled, and result_at
-- keeps an action from before it that is still being carried out from settling it.
UPDATE inbox_item
SET details = (details - 'squad_handoff') || @result_details::jsonb, settled_at = NULL,
    result_at = clock_timestamp()
WHERE issue_id = @issue_id
  AND recipient_type = 'member'
  AND type = 'new_comment'
  AND details->>'comment_id' = sqlc.arg('comment_id')::uuid::text
  AND details->>'squad_handoff' = 'true';

-- name: ListWaitingRuns :many
-- The runs on the issue that left a wait which starts an agent again by itself:
-- the same waits as ListWorkspaceSelfWaitingSummaryRows, set by an agent.
SELECT DISTINCT w.source_task_id::uuid AS task_id
FROM issue_wakeup w
WHERE w.workspace_id = @workspace_id
  AND w.issue_id = @issue_id
  AND w.source_task_id IS NOT NULL
  AND w.enabled
  AND w.system_rule IS NULL
  AND w.mode = 'once'
  AND (
      (w.expires_at IS NOT NULL AND w.expires_at > now())
      OR (w.kind = 'at' AND w.next_fire_at IS NOT NULL AND w.next_fire_at > now())
      OR (w.kind = 'event' AND w.condition IS NOT NULL AND w.expires_at IS NULL)
  );

-- name: ListIssuesWithPendingReports :many
-- Keyset-paged scan for the self-healing sweeper, longest waiting first.
SELECT issue_id, workspace_id, min(created_at)::timestamptz AS waiting_since
FROM issue_pending_report
GROUP BY issue_id, workspace_id
HAVING sqlc.narg('after_waiting_since')::timestamptz IS NULL
    OR (min(created_at), issue_id) > (sqlc.narg('after_waiting_since')::timestamptz, sqlc.narg('after_issue_id')::uuid)
ORDER BY waiting_since, issue_id
LIMIT @row_limit;

-- name: GetIssueNotifyCursor :one
SELECT * FROM issue_notify_cursor
WHERE issue_id = @issue_id;

-- name: MarkIssueCommentSettled :exec
-- Remembers the last report delivered on the issue; the timeline never folds it
-- as an internal handoff.
INSERT INTO issue_notify_cursor (issue_id, workspace_id, last_settled_comment_id, settled_at, updated_at)
VALUES (@issue_id, @workspace_id, @comment_id, now(), now())
ON CONFLICT (issue_id) DO UPDATE
SET workspace_id = EXCLUDED.workspace_id,
    last_settled_comment_id = EXCLUDED.last_settled_comment_id,
    settled_at = EXCLUDED.settled_at,
    updated_at = now();

-- name: ClearPendingIssueNotify :exec
-- The pending columns are only written by servers from before
-- issue_pending_report. settleReports moves what they left behind there.
UPDATE issue_notify_cursor
SET pending_since = NULL,
    pending_comment_id = NULL,
    updated_at = now()
WHERE issue_id = @issue_id;

-- name: ListPendingIssueNotifyCursors :many
-- Issues where such a server left a pending comment, oldest first. Uses
-- idx_issue_notify_cursor_pending_since.
SELECT issue_id, workspace_id
FROM issue_notify_cursor
WHERE pending_since IS NOT NULL
ORDER BY pending_since, issue_id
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

-- name: IsDelegatedRecoveryStranded :one
-- Whether the recovery signal of @task_id's failure is unsettled and no
-- unfinished run carries it. The coordinator may take it along on a run it
-- already had queued, which can belong to another request. That run settles the
-- signal in the transaction that ends it, so one statement has to read both.
SELECT EXISTS (
    SELECT 1
    FROM comment c
    WHERE c.source_task_id = @task_id::uuid
      AND c.author_type = 'system'
      AND c.type = 'progress_update'
      AND c.recovery_settled_at IS NULL
      AND c.deleted_at IS NULL
      AND NOT EXISTS (
          SELECT 1 FROM agent_task_queue t
          WHERE t.issue_id = c.issue_id
            AND t.status IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory')
            AND (t.trigger_comment_id = c.id OR c.id = ANY(t.coalesced_comment_ids))
      )
)::boolean AS stranded;

-- name: ListFailedRunsBeingRecovered :many
-- The failed runs of the issue whose unsettled recovery signal an unfinished run
-- carries. The signal is on the coordinator's issue, which can be another one.
-- OFFSET 0 changes no result. It keeps the planner from turning EXISTS into a
-- join that starts from every unsettled signal on the server, so signals are
-- looked up by the issue's failed runs.
SELECT failed.id
FROM agent_task_queue failed
WHERE failed.issue_id = @issue_id::uuid
  AND failed.status = 'failed'
  AND EXISTS (
      SELECT 1
      FROM comment c
      JOIN agent_task_queue t ON t.issue_id = c.issue_id
      WHERE c.source_task_id = failed.id
        AND c.author_type = 'system'
        AND c.type = 'progress_update'
        AND c.recovery_settled_at IS NULL
        AND c.deleted_at IS NULL
        AND t.status IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory')
        AND (t.trigger_comment_id = c.id OR c.id = ANY(t.coalesced_comment_ids))
      OFFSET 0
  );

-- name: GetReportRun :one
-- The run that wrote a report, or its last automatic retry, which answers for
-- the attempts before it.
WITH RECURSIVE attempt AS (
    SELECT t.id, t.issue_id, t.status, 0 AS depth
    FROM comment report
    JOIN agent_task_queue t ON t.id = report.source_task_id
    WHERE report.id = @comment_id::uuid
    UNION ALL
    SELECT retry.id, retry.issue_id, retry.status, a.depth + 1
    FROM attempt a
    JOIN agent_task_queue retry ON retry.issue_id = a.issue_id AND retry.retry_of_task_id = a.id
    WHERE a.depth < 256
)
SELECT id, status FROM attempt ORDER BY depth DESC LIMIT 1;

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
