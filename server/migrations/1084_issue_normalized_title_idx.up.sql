-- MUL-12667: every issue create looks for an open issue with the same
-- normalized title (FindActiveDuplicateIssue), which read the whole workspace.
-- The key is a hash because a title can exceed the B-tree row size limit.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_issue_workspace_normalized_title
    ON issue (workspace_id, (md5(lower(btrim(regexp_replace(title, '[[:space:]]+', ' ', 'g'))))::uuid))
    WHERE triage_state IS NULL;
