-- Account deletion (MUL-10631) removes the account's pins in every workspace it
-- ever joined; the existing indexes lead with the workspace.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_pinned_item_user ON pinned_item (user_id);
