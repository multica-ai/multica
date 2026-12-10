-- Manual ordering position for workspace doc folders and docs within their parent.
-- NULL means unpositioned (falls back to natural title order after positioned siblings).
ALTER TABLE doc_folder ADD COLUMN IF NOT EXISTS position DOUBLE PRECISION;
ALTER TABLE doc ADD COLUMN IF NOT EXISTS position DOUBLE PRECISION;
