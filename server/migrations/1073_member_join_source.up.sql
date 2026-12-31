-- MUL-12580: record how each workspace member joined (creator, email_invite,
-- share_link), the originating invitation or share-link ID, and the inviting
-- user ID. All three columns are nullable so historical rows stay NULL without
-- a backfill and the ALTER TABLE remains catalog-only.
ALTER TABLE member
    ADD COLUMN IF NOT EXISTS join_source TEXT,
    ADD COLUMN IF NOT EXISTS join_source_id UUID,
    ADD COLUMN IF NOT EXISTS invited_by UUID;

ALTER TABLE member
    DROP CONSTRAINT IF EXISTS member_join_source_check,
    ADD CONSTRAINT member_join_source_check
    CHECK (join_source IS NULL OR join_source IN ('creator', 'email_invite', 'share_link')) NOT VALID;
