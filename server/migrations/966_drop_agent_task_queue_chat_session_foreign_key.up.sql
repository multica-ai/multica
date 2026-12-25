-- MUL-11576: retire the 16 legacy foreign keys to chat_session, chat_message,
-- comment, project, skill and member (MUL-11569), one key per migration,
-- 966-981. The application owns both of their jobs:
--
--   - on delete, every path that deletes one of these parents deletes or
--     detaches its children first, in the same transaction (MUL-11572), and
--     so do the issue delete for its comments (MUL-11573) and the agent delete
--     for its chat sessions (MUL-11575);
--   - on write, every child write holds an explicit lock on the parent or
--     takes, in its own statement, the FOR KEY SHARE lock the key used to
--     take, and writes nothing once the parent is gone.
--
-- Both shipped a release before these migrations, so a server still rolling
-- out does not rely on the keys either.
--
-- DROP CONSTRAINT is catalog-only, but it takes ACCESS EXCLUSIVE on both the
-- referencing and the referenced table, and agent_task_queue, attachment,
-- chat_message, comment and issue are read on almost every request. Each key
-- drops alone, so a transaction holds only the two tables its key names, and
-- fails fast to be retried on the next run rather than queueing traffic
-- behind a pending lock, the same as 825.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE agent_task_queue DROP CONSTRAINT IF EXISTS agent_task_queue_chat_session_id_fkey;
