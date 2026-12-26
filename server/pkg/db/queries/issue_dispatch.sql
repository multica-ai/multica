-- name: LockIssueDispatchCaller :one
-- The authenticated run can hand off across issues, only while it is running.
-- Never wait for a completion that may itself need the target issue lock.
SELECT t.originator_user_id, t.accountable_user_id
FROM agent_task_queue t JOIN agent a ON a.id = t.agent_id
WHERE t.id = @task_id AND t.agent_id = @agent_id AND t.status = 'running'
  AND a.workspace_id = @workspace_id AND a.archived_at IS NULL AND a.kind = 'user'
FOR SHARE OF t NOWAIT;

-- name: LockIssueDispatchRuntime :one
-- Keep readiness valid through commit. Claim and teardown can take the
-- runtime before the agent, so fail closed instead of waiting in reverse.
SELECT id FROM agent_runtime
WHERE id = @runtime_id AND workspace_id = @workspace_id
FOR SHARE NOWAIT;

-- name: IssueDispatchBusy :one
-- This operation promises a new run. Even work in a different thread or
-- deferred outside the ordinary pending slot precludes that promise.
SELECT EXISTS (
    SELECT 1 FROM agent_task_queue
    WHERE issue_id = @issue_id AND agent_id = @agent_id
      AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
)::boolean AS busy;
