-- When the recipient last put an agent to work on the issue after this row
-- arrived. That settles what the row asked of them, also once the run is over.
-- NULL means they have not. Nullable with no default: a catalog-only change.
ALTER TABLE inbox_item ADD COLUMN IF NOT EXISTS settled_at TIMESTAMPTZ;
