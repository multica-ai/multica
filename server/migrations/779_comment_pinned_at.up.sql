ALTER TABLE comment
    ADD COLUMN pinned_at TIMESTAMPTZ NULL,
    ADD COLUMN pinned_by_type TEXT NULL,
    ADD COLUMN pinned_by_id UUID NULL;

-- NOT VALID + VALIDATE keeps the ACCESS EXCLUSIVE lock instantaneous; the scan
-- runs under VALIDATE's SHARE UPDATE EXCLUSIVE lock, which allows reads and writes.
ALTER TABLE comment
    ADD CONSTRAINT comment_pinned_consistency CHECK (
        (pinned_at IS NULL AND pinned_by_type IS NULL AND pinned_by_id IS NULL)
        OR (pinned_at IS NOT NULL AND pinned_by_type IS NOT NULL AND pinned_by_id IS NOT NULL)
    ) NOT VALID;
ALTER TABLE comment VALIDATE CONSTRAINT comment_pinned_consistency;
