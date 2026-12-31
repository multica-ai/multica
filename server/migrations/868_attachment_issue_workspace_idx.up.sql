-- ListAttachmentsByIssue runs on every issue detail read and filters on
-- issue_id and workspace_id. With one index per column, the planner ANDs the
-- two bitmaps whenever it expects a small workspace (every generic plan, and
-- any workspace outside the column's most common values), which reads that
-- workspace's whole range of idx_attachment_workspace_size to keep about a
-- dozen rows (MUL-11539). With both columns in one key it is one exact lookup.
-- created_at stays out of the key so B-tree deduplication still packs an
-- issue's entries together, keeping this index about the size of the one 869
-- drops; sorting the dozen rows it returns costs next to nothing.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_attachment_issue_workspace
    ON attachment (issue_id, workspace_id)
    WHERE issue_id IS NOT NULL;
