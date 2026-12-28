-- MUL-11571: retire agent_task_queue's legacy foreign key to autopilot_run
-- (MUL-11569). The application already owns both of its jobs:
--
--   - on delete: only workspace teardown deletes autopilot runs
--     (DeleteWorkspaceAutopilotRuns), and it deletes the workspace's tasks
--     first (deleteWorkspaceTasks), so ON DELETE SET NULL had nothing left to
--     update. A task of another workspace naming one of the runs would keep
--     the id; every reader reaches the run through a join and finds none;
--   - on write: CreateAutopilotTask is fenced against that teardown by
--     lock_task_owner_rows (migration 284), not by this key.
--
-- The drop locks agent_task_queue, which is hot, so it runs alone. Same
-- fail-fast settings as 936; server/cmd/migrate/README.md describes running it
-- by hand at a quiet time.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_autopilot_run_id_fkey;
