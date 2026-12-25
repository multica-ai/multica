-- chat_turn autopilots fall back to run_only, the mode before 960. The
-- narrower CHECK goes back NOT VALID so no scan runs under ACCESS EXCLUSIVE;
-- the UPDATE in the same transaction already made every row satisfy it, and
-- PostgreSQL enforces it on all new writes.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE autopilot
    DROP CONSTRAINT IF EXISTS autopilot_execution_mode_check;

UPDATE autopilot
SET execution_mode = 'run_only'
WHERE execution_mode = 'chat_turn';

ALTER TABLE autopilot
    ADD CONSTRAINT autopilot_execution_mode_check
        CHECK (execution_mode IN ('create_issue', 'run_only')) NOT VALID,
    DROP COLUMN IF EXISTS target_chat_session_id;
