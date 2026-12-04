DROP INDEX IF EXISTS comment_issue_pinned_idx;
ALTER TABLE comment DROP CONSTRAINT IF EXISTS comment_pinned_consistency;
ALTER TABLE comment
    DROP COLUMN IF EXISTS pinned_by_id,
    DROP COLUMN IF EXISTS pinned_by_type,
    DROP COLUMN IF EXISTS pinned_at;
