-- settled_at: when the recipient last put an agent to work on the issue after
-- this row arrived. That settles what the row asked of them, also once the run
-- is over. NULL means they have not.
-- result_at: when a handoff the recipient followed live became its request's
-- result. The row is news from then on, not from created_at, so only what they
-- do later settles it. NULL for every other row.
-- Both nullable with no default: a catalog-only change.
ALTER TABLE inbox_item
    ADD COLUMN IF NOT EXISTS settled_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS result_at TIMESTAMPTZ;
