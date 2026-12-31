-- Account deletion (MUL-10631) deletes the account's task tokens inside the
-- deletion request, under the account and invitation row locks.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_task_token_user ON task_token (user_id);
