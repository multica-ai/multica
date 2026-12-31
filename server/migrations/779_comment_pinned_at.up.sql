ALTER TABLE comment
    ADD COLUMN pinned_at TIMESTAMPTZ NULL,
    ADD COLUMN pinned_by_type TEXT NULL,
    ADD COLUMN pinned_by_id UUID NULL;

-- NOT VALID keeps the ACCESS EXCLUSIVE lock instantaneous; migration 781
-- validates it. The validation must stay in its own file: the migrate runner
-- sends a whole file to a single conn.Exec, so every statement in a file shares
-- one implicit transaction and the ACCESS EXCLUSIVE taken above would be held
-- through the validation scan of every comment (the 259/260 pattern).
ALTER TABLE comment
    ADD CONSTRAINT comment_pinned_consistency CHECK (
        (pinned_at IS NULL AND pinned_by_type IS NULL AND pinned_by_id IS NULL)
        OR (pinned_at IS NOT NULL AND pinned_by_type IS NOT NULL AND pinned_by_id IS NOT NULL)
    ) NOT VALID;
