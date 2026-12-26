-- idx_project_title_bigm (039) indexes the same LOWER(title) expression, and
-- project search only uses LOWER(title) LIKE, which it serves. The migration
-- runner executes this only when that bigram index has the exact valid and
-- ready shape; pg_bigm-less databases record a no-op and keep this fallback
-- from 141.
DROP INDEX CONCURRENTLY IF EXISTS idx_project_title_trgm;
