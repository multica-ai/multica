-- Built-in reply actions on agent comments (MUL-11939).
--
-- An agent reply can carry 1 to 3 deterministic built-in platform actions
-- (set_status, mark_duplicate, assign, set_priority, resolve_thread) that a
-- member runs with a single click without starting another agent run.
--
-- Nullable JSONB with no default is metadata-only and instant on this hot
-- table. Only agent runs can set it on comment create, so regular members
-- cannot forge built-in action blocks.
ALTER TABLE comment ADD COLUMN IF NOT EXISTS reply_actions JSONB;
