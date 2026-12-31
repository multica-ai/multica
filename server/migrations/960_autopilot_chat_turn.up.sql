-- Project Workbench (MUL-11612): lets an autopilot post a chat turn. Split out
-- of 953 so the autopilot lock is never taken while project or chat_session
-- locks are held.
--
-- One ALTER, so ACCESS EXCLUSIVE is acquired once. The new column is nullable
-- (metadata-only), and the wider CHECK is added NOT VALID so no table scan runs
-- under that lock: every existing row already satisfies the narrower check it
-- replaces. 961 validates in its own transaction. Databases that ran the
-- earlier combined 953 end up with the same column and constraint.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE autopilot
    ADD COLUMN IF NOT EXISTS target_chat_session_id UUID,
    DROP CONSTRAINT IF EXISTS autopilot_execution_mode_check,
    ADD CONSTRAINT autopilot_execution_mode_check
        CHECK (execution_mode IN ('create_issue', 'run_only', 'chat_turn')) NOT VALID;
