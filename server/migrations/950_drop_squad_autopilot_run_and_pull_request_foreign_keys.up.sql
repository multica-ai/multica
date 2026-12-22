-- MUL-11571: retire legacy foreign keys whose parent rows only workspace
-- teardown deletes, and which it already clears explicitly (MUL-11569):
--
--   - webhook_delivery.autopilot_run_id -> autopilot_run and
--     autopilot_run.squad_id -> squad (both SET NULL): teardown deletes every
--     delivery and every run of the workspace (DeleteWorkspaceLeafData,
--     DeleteWorkspaceAutopilotRuns) before its runs and squads, so neither
--     action has a row left to update;
--   - github_pull_request_check_suite.pr_id -> github_pull_request (CASCADE):
--     teardown deletes the suites by pr_id, and nothing writes the table any
--     more, so no write can race it;
--   - issue_pull_request.pull_request_id -> github_pull_request (CASCADE):
--     teardown deletes the links by pull_request_id. A link is written for an
--     issue of the pull request's own workspace, and the write locks that
--     issue (FOR KEY SHARE, today through issue_pull_request.issue_id), which
--     waits for the FOR UPDATE teardown takes on every issue of the workspace
--     before it deletes anything (LockWorkspaceTaskOwnerIssues). A link
--     therefore either commits before teardown's cleanup reads it or finds
--     its issue gone, and dropping this key does not change that.
--
-- All six tables are cold, so one transaction drops all four keys. It takes
-- webhook_delivery before autopilot_run, the order queries that join the two
-- read them in (ResumeFailedWebhookIssueDelivery). Same fail-fast settings as
-- 936.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE webhook_delivery DROP CONSTRAINT IF EXISTS webhook_delivery_autopilot_run_id_fkey;
ALTER TABLE autopilot_run DROP CONSTRAINT IF EXISTS autopilot_run_squad_id_fkey;
ALTER TABLE github_pull_request_check_suite DROP CONSTRAINT IF EXISTS github_pull_request_check_suite_pr_id_fkey;
ALTER TABLE issue_pull_request DROP CONSTRAINT IF EXISTS issue_pull_request_pull_request_id_fkey;
