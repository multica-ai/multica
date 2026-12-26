-- MUL-11577: retire the last legacy foreign keys (MUL-11569), 39 keys in 34
-- migrations, 993-1026. After them the database has no foreign key at all. The
-- application owns both jobs the keys did:
--
--   - on delete, every path that deletes an issue, agent, runtime, task,
--     autopilot, squad, label or legacy Lark installation deletes or detaches
--     the rows that name it first, in the same transaction (MUL-11573,
--     MUL-11575, MUL-11571);
--   - on write, every child write holds an explicit lock on its parent or
--     takes, in its own statement, the FOR KEY SHARE lock the key used to
--     take, and writes nothing once the parent is gone.
--
-- Both shipped a release before these migrations, so a server still rolling
-- out does not rely on the keys either.
--
-- DROP CONSTRAINT is catalog-only, but it takes ACCESS EXCLUSIVE on both the
-- referencing and the referenced table, and issue, agent, agent_runtime,
-- agent_task_queue, comment and task_message are read on almost every request.
-- Each migration drops the keys of one referencing table to one parent, so a
-- transaction holds at most those two tables, and fails fast to be retried on
-- the next run rather than queueing traffic behind a pending lock, the same as
-- 825. The keys that lock agent_task_queue run back to back (999-1007).
--
-- This first one drops the five keys to lark_installation. No code has written
-- these six tables since #4412, so they are all cold and one transaction holds
-- them together.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE lark_binding_token DROP CONSTRAINT IF EXISTS lark_binding_token_installation_id_fkey;
ALTER TABLE lark_chat_session_binding DROP CONSTRAINT IF EXISTS lark_chat_session_binding_installation_id_fkey;
ALTER TABLE lark_inbound_audit DROP CONSTRAINT IF EXISTS lark_inbound_audit_installation_id_fkey;
ALTER TABLE lark_inbound_message_dedup DROP CONSTRAINT IF EXISTS lark_inbound_message_dedup_installation_id_fkey;
ALTER TABLE lark_user_binding DROP CONSTRAINT IF EXISTS lark_user_binding_installation_fk;
