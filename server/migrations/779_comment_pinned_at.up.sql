ALTER TABLE comment
    ADD COLUMN pinned_at TIMESTAMPTZ NULL,
    ADD COLUMN pinned_by_type TEXT NULL,
    ADD COLUMN pinned_by_id UUID NULL;

ALTER TABLE comment
    ADD CONSTRAINT comment_pinned_consistency CHECK (
        (pinned_at IS NULL AND pinned_by_type IS NULL AND pinned_by_id IS NULL)
        OR (pinned_at IS NOT NULL AND pinned_by_type IS NOT NULL AND pinned_by_id IS NOT NULL)
    );

CREATE INDEX comment_issue_pinned_idx ON comment (issue_id, pinned_at) WHERE pinned_at IS NOT NULL;
