-- Account deletion (MUL-10631) deletes the account's daemon tokens inside the
-- deletion request, under the account and invitation row locks.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_daemon_token_owner ON daemon_token (owner_id);
