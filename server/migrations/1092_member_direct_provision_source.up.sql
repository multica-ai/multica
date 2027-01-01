-- Record direct provisioning separately from invitations and share links.
-- NOT VALID keeps this catalog-only and still checks new writes.
ALTER TABLE member
    DROP CONSTRAINT IF EXISTS member_join_source_check,
    ADD CONSTRAINT member_join_source_check
    CHECK (join_source IS NULL OR join_source IN ('creator', 'email_invite', 'share_link', 'direct_provision')) NOT VALID;