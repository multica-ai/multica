-- name: UpsertCommentDeliveryObligation :one
-- Only persist references in the selected workspace. An old admission racing
-- an edit cannot replace a newer revision or reset its retry schedule.
WITH admission_agent AS MATERIALIZED (
    SELECT a.id, a.workspace_id FROM agent a
    WHERE a.id = @agent_id AND a.workspace_id = @workspace_id
    FOR KEY SHARE OF a
), admission_owners AS MATERIALIZED (
    SELECT a.id, a.workspace_id,
           lock_task_owner_rows(a.id, (
               SELECT c.issue_id FROM comment c
               WHERE c.id = @comment_id AND c.workspace_id = a.workspace_id
           ), NULL)::boolean AS locked
    FROM admission_agent a
), admission_source AS MATERIALIZED (
    -- Recheck the locked tuple after an owner/edit wait, before INSERT can
    -- wait on a withdrawn obligation and reuse its older statement snapshot.
    SELECT c.* FROM comment c
    JOIN admission_owners a ON a.workspace_id = c.workspace_id AND a.locked
    JOIN issue i ON i.id = c.issue_id AND i.workspace_id = c.workspace_id
    WHERE c.id = @comment_id
      AND c.revision = @source_revision AND c.content = @source_content
      AND c.deleted_at IS NULL
      AND NOT COALESCE(@agent_id::uuid = ANY(c.suppressed_agent_ids), false)
    FOR SHARE OF c
)
INSERT INTO comment_delivery_obligation (
    workspace_id, issue_id, comment_id, agent_id, comment_revision, comment_content, input_updated_at,
    actor_type, actor_id, originator_user_id, authoring_task_id,
    runtime_requester_user_id, runtime_source_task_id
)
SELECT c.workspace_id, c.issue_id, c.id, a.id, c.revision, c.content, c.updated_at,
       @actor_type, sqlc.narg(actor_id)::uuid, sqlc.narg(originator_user_id)::uuid, sqlc.narg(authoring_task_id)::uuid,
       sqlc.narg(runtime_requester_user_id)::uuid, sqlc.narg(runtime_source_task_id)::uuid
FROM admission_source c
JOIN admission_agent a ON a.workspace_id = c.workspace_id
ON CONFLICT (comment_id, agent_id) DO UPDATE
SET comment_revision = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
             AND EXCLUDED.comment_content IS DISTINCT FROM comment_delivery_obligation.comment_content
        THEN EXCLUDED.comment_revision ELSE comment_delivery_obligation.comment_revision
    END,
    comment_content = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
        THEN EXCLUDED.comment_content ELSE comment_delivery_obligation.comment_content
    END,
    actor_type = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
             AND EXCLUDED.comment_content IS DISTINCT FROM comment_delivery_obligation.comment_content
        THEN EXCLUDED.actor_type ELSE comment_delivery_obligation.actor_type
    END,
    actor_id = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
             AND EXCLUDED.comment_content IS DISTINCT FROM comment_delivery_obligation.comment_content
        THEN EXCLUDED.actor_id ELSE comment_delivery_obligation.actor_id
    END,
    originator_user_id = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
             AND EXCLUDED.comment_content IS DISTINCT FROM comment_delivery_obligation.comment_content
        THEN EXCLUDED.originator_user_id ELSE comment_delivery_obligation.originator_user_id
    END,
    authoring_task_id = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
             AND EXCLUDED.comment_content IS DISTINCT FROM comment_delivery_obligation.comment_content
        THEN EXCLUDED.authoring_task_id ELSE comment_delivery_obligation.authoring_task_id
    END,
    runtime_requester_user_id = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
             AND EXCLUDED.comment_content IS DISTINCT FROM comment_delivery_obligation.comment_content
        THEN EXCLUDED.runtime_requester_user_id ELSE comment_delivery_obligation.runtime_requester_user_id
    END,
    runtime_source_task_id = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
             AND EXCLUDED.comment_content IS DISTINCT FROM comment_delivery_obligation.comment_content
        THEN EXCLUDED.runtime_source_task_id ELSE comment_delivery_obligation.runtime_source_task_id
    END,
    input_updated_at = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
             AND EXCLUDED.comment_content IS DISTINCT FROM comment_delivery_obligation.comment_content
        THEN EXCLUDED.input_updated_at ELSE comment_delivery_obligation.input_updated_at
    END,
    next_attempt_at = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
             AND EXCLUDED.comment_content IS DISTINCT FROM comment_delivery_obligation.comment_content THEN now()
        ELSE comment_delivery_obligation.next_attempt_at
    END,
    lease_until = CASE
        WHEN EXCLUDED.comment_revision > comment_delivery_obligation.comment_revision
             AND EXCLUDED.comment_content IS DISTINCT FROM comment_delivery_obligation.comment_content THEN '-infinity'::timestamptz
        ELSE comment_delivery_obligation.lease_until
    END
RETURNING *;

-- name: GetCommentDeliveryObligation :one
SELECT * FROM comment_delivery_obligation
WHERE workspace_id = @workspace_id AND comment_id = @comment_id AND agent_id = @agent_id;

-- name: DeleteCommentDeliveryObligation :exec
-- A drain of an older comment revision must not settle a later edit.
DELETE FROM comment_delivery_obligation
WHERE workspace_id = @workspace_id AND comment_id = @comment_id
  AND agent_id = @agent_id AND comment_revision = @comment_revision;

-- name: SettleRefusedCommentDeliveryObligation :exec
-- Settles a deterministic terminal refusal for one claimed (comment, revision,
-- agent) obligation: deletes the claimed obligation and records the refused
-- agent in comment.suppressed_agent_ids for this exact comment text without
-- advancing comment.revision or updated_at. Completion reconciliation skips
-- suppressed agents for this version, while a later content edit resets
-- suppressed_agent_ids in UpdateComment.
-- Lock order matches UpdateComment / DeleteComment:
-- issue -> comment -> comment_delivery_obligation.
WITH locked_issue AS MATERIALIZED (
    SELECT issue.id
    FROM issue
    JOIN comment ON comment.issue_id = issue.id
                AND comment.workspace_id = issue.workspace_id
    WHERE comment.id = @comment_id
      AND comment.workspace_id = @workspace_id
    FOR KEY SHARE OF issue
), issue_fence AS MATERIALIZED (
    SELECT count(*) AS locked_count FROM locked_issue
), locked_comment AS MATERIALIZED (
    SELECT c.id
    FROM comment c
    CROSS JOIN issue_fence
    WHERE c.id = @comment_id
      AND c.workspace_id = @workspace_id
      AND issue_fence.locked_count >= 0
    FOR NO KEY UPDATE OF c
), comment_fence AS MATERIALIZED (
    SELECT count(*) AS comment_count FROM locked_comment
), deleted_obligation AS (
    DELETE FROM comment_delivery_obligation o
    USING comment_fence
    WHERE o.workspace_id = @workspace_id
      AND o.comment_id = @comment_id
      AND o.agent_id = @agent_id
      AND o.comment_revision = @comment_revision
      AND o.lease_until = @lease_until
      AND comment_fence.comment_count >= 0
    RETURNING o.comment_id
)
UPDATE comment
SET suppressed_agent_ids = CASE
    WHEN COALESCE(@agent_id::uuid = ANY(comment.suppressed_agent_ids), false)
    THEN comment.suppressed_agent_ids
    ELSE array_append(COALESCE(comment.suppressed_agent_ids, ARRAY[]::uuid[]), @agent_id::uuid)
END
WHERE comment.id = @comment_id
  AND comment.workspace_id = @workspace_id
  AND EXISTS (SELECT 1 FROM deleted_obligation)
  AND comment.deleted_at IS NULL
  AND comment.revision >= @comment_revision
  AND comment.content = @comment_content;

-- name: ClaimCommentDeliveryObligations :many
-- Retry backoff is independent of active ownership. Completed attempts release
-- their lease; crashed attempts become eligible after the lease expires.
-- The constant inner LIMIT (the drainer's per-tick cap) bounds the row
-- estimate of a cached generic plan, where @batch_size is unknown and would
-- otherwise be costed as a tenth of the due rows, turning the update into a hash
-- join over every workspace's rows. The outer LIMIT pulls rows one at a time,
-- so only the requested batch is locked and claimed, in due order.
WITH due AS (
    SELECT workspace_id, comment_id, agent_id
    FROM (
        SELECT workspace_id, comment_id, agent_id
        FROM comment_delivery_obligation
        WHERE next_attempt_at <= now() AND lease_until <= now()
        ORDER BY next_attempt_at, comment_id, agent_id
        LIMIT 50
        FOR UPDATE SKIP LOCKED
    ) capped
    LIMIT @batch_size
)
UPDATE comment_delivery_obligation o
SET next_attempt_at = now() + interval '30 seconds',
    lease_until = now() + interval '30 seconds'
FROM due
WHERE o.workspace_id = due.workspace_id AND o.comment_id = due.comment_id AND o.agent_id = due.agent_id
RETURNING o.*;

-- name: CommentDeliveryObligationCoverage :one
-- The issue, revision and input time come from the claimed obligation. Reading
-- comment_delivery_obligation here would replan this statement whenever that
-- small, busy table is analyzed, and planning costs far more than running it:
-- each reference to agent_task_queue makes the planner check all of its
-- indexes. So the task table is read once, in runs (MUL-12315). A claim that
-- was overtaken by an edit is judged by its own revision; settling it is
-- harmless because DeleteCommentDeliveryObligation matches that revision.
WITH runs AS MATERIALIZED (
    SELECT t.id, t.status, t.created_at, t.dispatched_at, t.cancelled_by_type, t.cancelled_by_id, t.failure_reason,
           (t.trigger_comment_id = @comment_id OR @comment_id = ANY(t.coalesced_comment_ids)) AS assigned,
           @comment_id = ANY(t.delivered_comment_ids) AS delivered,
           t.context -> 'delivered_comment_revisions' -> (sqlc.arg(comment_id)::uuid)::text AS delivered_revision,
           t.context -> 'cancelled_comment_revisions' -> (sqlc.arg(comment_id)::uuid)::text AS cancelled_revision,
           t.context ->> 'comment_change_cancelled_task_id' AS change_cancelled_task_id
    FROM agent_task_queue t
    WHERE t.issue_id = @issue_id
      -- IS TRUE keeps agent_id a plain filter. As an index condition it makes
      -- the planner also read every task the agent ever ran.
      AND (t.agent_id = @agent_id) IS TRUE
      AND (t.trigger_comment_id = @comment_id OR @comment_id = ANY(t.coalesced_comment_ids)
           OR @comment_id = ANY(t.delivered_comment_ids))
)
SELECT
    EXISTS (
        SELECT 1 FROM runs t
        WHERE (t.status IN ('completed', 'failed', 'cancelled') AND t.delivered
               -- Editing or deleting another input cancels the whole claimed
               -- batch and requeues the survivors. That cancellation did not
               -- finish this input, so its receipt does not cover it.
               AND t.change_cancelled_task_id IS DISTINCT FROM t.id::text
               AND (
                   (jsonb_typeof(t.delivered_revision) = 'number'
                    AND t.delivered_revision >= to_jsonb(@comment_revision::bigint))
                   -- Older claimers write IDs only. Never let that fallback
                   -- override an explicit revision or acknowledge a later edit.
                   OR (t.delivered_revision IS NULL AND t.dispatched_at >= @input_updated_at)
               ))
           OR (t.status = 'cancelled' AND t.cancelled_by_type IN ('member', 'agent')
               AND t.cancelled_by_id IS NOT NULL
               AND jsonb_typeof(t.cancelled_revision) = 'number'
               AND t.cancelled_revision >= to_jsonb(@comment_revision::bigint)
               AND t.assigned)
           -- Two-step verification turned this input away for good. Another
           -- run would only be turned away again.
           OR (t.assigned AND t.created_at >= @input_updated_at
               AND t.failure_reason IN ('verification_expired', 'verification_unattributed'))
    ) OR EXISTS (
        -- Stop after two system-terminated tasks created for this input.
        -- Earlier coalesced tasks do not consume a new text version's budget.
        -- Repairing a batch after a comment edit/delete is recoverable; only
        -- a marker for this exact task excludes its cancellation from the limit.
        SELECT 1 FROM runs t
        WHERE t.assigned AND t.created_at >= @input_updated_at
          AND (t.status = 'failed' OR (
              t.status = 'cancelled' AND (t.cancelled_by_type IS NULL OR t.cancelled_by_type = 'system')
              AND t.change_cancelled_task_id IS DISTINCT FROM t.id::text
          ))
        LIMIT 1 OFFSET 1
    ) OR EXISTS (
        SELECT 1 FROM task_supplement s
        JOIN agent_task_queue t ON t.id = s.task_id
        JOIN comment c ON c.id = s.comment_id AND c.workspace_id = s.workspace_id
        WHERE s.workspace_id = @workspace_id AND s.comment_id = @comment_id AND t.agent_id = @agent_id
          AND (c.author_type <> 'agent' OR s.status = 'delivered')
          -- A confirmed miss is what this obligation was accepted for.
          AND s.failure_reason IS DISTINCT FROM 'turn_missed'
    ) AS settled,
    EXISTS (
        SELECT 1 FROM runs t
        WHERE t.assigned AND t.status IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory')
    ) AS planned;

-- name: DeleteCommentDeliveryObligationsForIssue :exec
DELETE FROM comment_delivery_obligation o USING issue i
WHERE i.id = @issue_id AND o.issue_id = i.id AND o.workspace_id = i.workspace_id;

-- name: DeleteCommentDeliveryObligationsForAgent :exec
DELETE FROM comment_delivery_obligation o USING agent a
WHERE a.id = @agent_id AND o.agent_id = a.id AND o.workspace_id = a.workspace_id;

-- name: DeleteCommentDeliveryObligationsForComment :exec
DELETE FROM comment_delivery_obligation o USING comment c
WHERE c.id = @comment_id AND o.comment_id = c.id AND o.workspace_id = c.workspace_id;

-- name: TryClaimCommentDeliveryObligation :one
-- Producers and background drainers share the same claim boundary. Re-admission
-- cannot dispatch a second run while another caller owns this revision.
UPDATE comment_delivery_obligation
SET lease_until = now() + interval '30 seconds',
    next_attempt_at = now() + interval '30 seconds'
WHERE workspace_id = @workspace_id AND comment_id = @comment_id AND agent_id = @agent_id
  AND comment_revision = @comment_revision AND lease_until <= now()
RETURNING *;

-- name: ReleaseCommentDeliveryObligation :exec
-- Input that is still pending after an attempt usually waits on an active
-- task, which WakeCommentDeliveryObligations reports when it ends. Until then
-- the next check backs off with the input's age: 30 seconds while it is new,
-- doubling to at most five minutes. A claim sets next_attempt_at equal to
-- lease_until, so a differing value is a wakeup that arrived during this
-- attempt and is kept.
UPDATE comment_delivery_obligation
SET lease_until = '-infinity',
    next_attempt_at = CASE
        WHEN next_attempt_at = lease_until
        THEN now() + LEAST(GREATEST(now() - created_at, interval '30 seconds'), interval '5 minutes')
        ELSE next_attempt_at
    END
WHERE workspace_id = @workspace_id AND comment_id = @comment_id AND agent_id = @agent_id
  AND comment_revision = @comment_revision AND lease_until = @lease_until;

-- name: WakeCommentDeliveryObligations :exec
-- A task of this agent on this issue reached a terminal state. Input waiting
-- for it becomes due now instead of at the end of its backoff. This runs after
-- the task's transaction commits and locks only these rows.
UPDATE comment_delivery_obligation o
SET next_attempt_at = now()
FROM issue i
WHERE i.id = @issue_id AND o.workspace_id = i.workspace_id AND o.issue_id = i.id
  AND o.agent_id = @agent_id AND o.next_attempt_at > now();

-- name: LockAgentForCommentDelivery :one
-- Agent first, before the owner fence and accepted input locks.
SELECT * FROM agent
WHERE id = @agent_id AND workspace_id = @workspace_id AND kind = 'user'
FOR KEY SHARE;

-- name: LockCommentDeliveryOwners :one
SELECT lock_task_owner_rows(@agent_id::uuid, @issue_id::uuid, sqlc.narg(runtime_id)::uuid)::boolean AS locked;

-- name: LockCommentDeliverySource :one
SELECT * FROM comment
WHERE id = @comment_id AND workspace_id = @workspace_id
FOR SHARE;

-- name: LockClaimedCommentDeliveryObligation :one
SELECT * FROM comment_delivery_obligation
WHERE workspace_id = @workspace_id AND comment_id = @comment_id AND agent_id = @agent_id
  AND comment_revision = @comment_revision AND lease_until = @lease_until
  AND lease_until > clock_timestamp()
FOR UPDATE;
