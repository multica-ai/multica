-- Account deletion (MUL-10631) removes the account's pinned chat agents in every
-- workspace it ever joined; the existing indexes lead with the workspace.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chat_pinned_agent_user ON chat_pinned_agent (user_id);
