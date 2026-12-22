-- idx_issue_title_bigm (036) indexes the same LOWER(title) expression, and
-- issue title search only uses LOWER(title) LIKE, which it serves. The
-- migration runner executes this only when that bigram index has the exact
-- valid and ready shape; pg_bigm-less databases record a no-op and keep this
-- fallback from 138.
DROP INDEX CONCURRENTLY IF EXISTS idx_issue_title_trgm;
