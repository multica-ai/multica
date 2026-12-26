-- A small, optional policy per agent. Keys are canonical project UUIDs.
-- A null cursor starts in queue order. The empty key is unprojected work.
CREATE TABLE agent_project_admission (
    agent_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    limits jsonb NOT NULL CHECK (jsonb_typeof(limits) = 'object'),
    last_project text
);

-- Use the same workspace-scoped attribution for queued and active tasks.
-- A quick create can name a project directly or inherit its parent's.
CREATE FUNCTION task_project_key(ws uuid, issue_ref uuid, chat_ref uuid, run_ref uuid, ctx jsonb)
RETURNS text LANGUAGE sql STABLE AS $$
    SELECT COALESCE(CASE
        WHEN issue_ref IS NOT NULL THEN
            (SELECT project_id::text FROM issue WHERE id = issue_ref AND workspace_id = ws)
        WHEN chat_ref IS NOT NULL THEN
            (SELECT project_id::text FROM chat_session WHERE id = chat_ref AND workspace_id = ws)
        WHEN run_ref IS NOT NULL THEN
            (SELECT a.project_id::text FROM autopilot_run ar JOIN autopilot a ON a.id = ar.autopilot_id
             WHERE ar.id = run_ref AND a.workspace_id = ws)
        WHEN ctx->>'type' = 'quick_create' THEN
            COALESCE(
                (SELECT id::text FROM project WHERE workspace_id = ws AND id =
                    CASE WHEN ctx->>'project_id' ~* '^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$'
                         THEN (ctx->>'project_id')::uuid END),
                (SELECT project_id::text FROM issue WHERE workspace_id = ws AND id =
                    CASE WHEN ctx->>'parent_issue_id' ~* '^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$'
                         THEN (ctx->>'parent_issue_id')::uuid END)
            )
    END, '')
$$;

-- Keep session, wakeup and process-cleanup fences identical in the indexed
-- and project-aware paths, both at candidate time and under the agent lock.
-- Only the queue row is a lock target. The runtime gate stays with the caller.
CREATE VIEW claimable_agent_task AS
SELECT atq.id, atq.agent_id, atq.runtime_id, atq.issue_id, atq.chat_session_id,
       atq.autopilot_run_id, atq.context,
       (COALESCE(atq.fire_at, atq.created_at) AT TIME ZONE 'UTC') - atq.priority * interval '1 hour' AS claim_rank
FROM agent_task_queue atq
WHERE atq.status = 'queued'
      AND (atq.context->>'wakeup_id' IS NULL OR EXISTS (
          SELECT 1 FROM issue_wakeup w
          WHERE w.id = (atq.context->>'wakeup_id')::uuid AND w.disabled_at IS NULL
            AND w.revision = (atq.context->>'wakeup_revision')::bigint
      ))
      -- An earlier run's daemon is still checking that run's leftover
      -- processes: leave later automatic work queued, holding no capacity,
      -- instead of starting it into the process-cleanup fence. Keep in sync
      -- with TaskHeldByProcessCleanupCheck.
      AND NOT EXISTS (
          SELECT 1 FROM agent_task_queue checking
          WHERE checking.agent_id = atq.agent_id
            AND checking.runtime_id = atq.runtime_id
            AND checking.failure_reason = 'cleanup_unconfirmed'
            AND checking.status = 'failed'
            AND checking.result->>'process_cleanup_confirmed' IS DISTINCT FROM 'true'
            AND (checking.result->>'process_cleanup_check_until')::timestamptz > now()
            AND NOT EXISTS (
                SELECT 1 FROM agent_task_queue manual
                WHERE manual.agent_id = atq.agent_id
                  AND manual.runtime_id = atq.runtime_id
                  AND manual.rerun_of_task_id IS NOT NULL
                  AND manual.retry_of_task_id IS NULL
                  AND manual.created_at > checking.completed_at
                  AND (manual.id = atq.id OR manual.status = 'completed')
            )
      )
      AND NOT EXISTS (
          SELECT 1 FROM agent_task_queue active
          WHERE active.agent_id = atq.agent_id
            AND active.status IN ('dispatched', 'running', 'waiting_local_directory')
            AND (
              (atq.issue_id IS NOT NULL AND active.issue_id = atq.issue_id)
              OR (atq.chat_session_id IS NOT NULL AND active.chat_session_id = atq.chat_session_id)
              OR (atq.doc_id IS NOT NULL AND active.doc_id = atq.doc_id)
              OR (
                atq.issue_id IS NULL
                AND atq.chat_session_id IS NULL
                AND atq.autopilot_run_id IS NULL
                AND atq.doc_id IS NULL
                AND active.issue_id IS NULL
                AND active.chat_session_id IS NULL
                AND active.autopilot_run_id IS NULL
                AND active.doc_id IS NULL
              )
            )
      )
      -- One chat runs its queue in the order it shows ("Send now" first), so
      -- an older message never passes its chat's head however long it waited.
      -- Same order as the visible-head selector above ListChatMessages.
      AND NOT EXISTS (
          SELECT 1 FROM agent_task_queue ahead
          WHERE ahead.chat_session_id = atq.chat_session_id
            AND ahead.agent_id = atq.agent_id
            AND ahead.runtime_id = atq.runtime_id
            AND ahead.status = 'queued'
            AND (-ahead.priority, ahead.created_at, ahead.id) < (-atq.priority, atq.created_at, atq.id)
      );

-- Resolve only this agent's active slots, including work on a prior runtime.
-- No slot counters to repair after completion, cancellation or a lost claim.
CREATE FUNCTION full_agent_projects(ws uuid, aid uuid, limits jsonb)
RETURNS text[] LANGUAGE sql STABLE AS $$
    SELECT ARRAY(
        SELECT project_key
        FROM (
            SELECT task_project_key(ws, t.issue_id, t.chat_session_id, t.autopilot_run_id, t.context) AS project_key
            FROM agent_task_queue t
            WHERE t.agent_id = aid AND t.status IN ('dispatched', 'running', 'waiting_local_directory')
        ) active
        GROUP BY project_key
        HAVING count(*) >= (limits->>project_key)::int
    )
$$;
