-- MUL-11130: once `multica login --remote` succeeds, its sign-in link stops
-- minting codes. Redeeming a code no longer deletes its row: the row is kept
-- as a marker with consumed_at set and expires_at moved to the redemption
-- time, so it can never be redeemed again, by this or by older server code.
-- While the marker exists, the browser page reports that the link was already
-- used instead of showing a code no CLI can redeem. The regular sweep removes
-- markers after a retention period, so the table stays small (live codes from
-- the last few minutes plus one marker per recent remote login) and still
-- needs no secondary index.
ALTER TABLE cli_login_code
    ADD COLUMN IF NOT EXISTS consumed_at TIMESTAMPTZ;
