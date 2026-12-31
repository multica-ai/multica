-- Restore the old vocabulary before clearing just the source the old schema
-- cannot represent. The table lock prevents a late direct-provision write.
ALTER TABLE member
    DROP CONSTRAINT IF EXISTS member_join_source_check,
    ADD CONSTRAINT member_join_source_check
    CHECK (join_source IS NULL OR join_source IN ('creator', 'email_invite', 'share_link')) NOT VALID;

UPDATE member SET join_source = NULL WHERE join_source = 'direct_provision';