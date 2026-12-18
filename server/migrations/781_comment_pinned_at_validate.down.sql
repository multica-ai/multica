-- PostgreSQL cannot mark a validated constraint NOT VALID again. Recreate it
-- to restore the state immediately after migration 779 (present, enforcing new
-- writes, not yet validated).
ALTER TABLE comment DROP CONSTRAINT IF EXISTS comment_pinned_consistency;
ALTER TABLE comment
    ADD CONSTRAINT comment_pinned_consistency CHECK (
        (pinned_at IS NULL AND pinned_by_type IS NULL AND pinned_by_id IS NULL)
        OR (pinned_at IS NOT NULL AND pinned_by_type IS NOT NULL AND pinned_by_id IS NOT NULL)
    ) NOT VALID;
