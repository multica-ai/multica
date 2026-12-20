-- The pinned list and the per-issue pin limit read an issue's pinned comments.
CREATE INDEX CONCURRENTLY IF NOT EXISTS comment_issue_pinned_idx ON comment (issue_id, pinned_at) WHERE pinned_at IS NOT NULL;
