-- Account deletion (MUL-10631) removes the account's search markers in every
-- workspace it ever joined; the primary key leads with the workspace.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_member_search_access_user ON member_search_access (user_id);
