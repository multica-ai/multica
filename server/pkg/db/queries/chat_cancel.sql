-- name: HasTaskMessages :one
-- Cancellation only needs to know whether the agent produced anything. A notice
-- is the runtime's own message, so a run with nothing else counts as empty.
SELECT EXISTS (SELECT 1 FROM task_message WHERE task_id = $1 AND type <> 'notice');
