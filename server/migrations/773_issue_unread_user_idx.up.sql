-- Account deletion (MUL-10631) removes the account's unread markers in every
-- workspace it ever joined; the primary key leads with the workspace.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_unread_user ON issue_unread (user_id);
