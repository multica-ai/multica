-- idx_project_description_bigm (039) indexes the same
-- LOWER(COALESCE(description, '')) expression, and project search only uses
-- it with LIKE, which that index serves. The migration runner executes this
-- only when the bigram index has the exact valid and ready shape;
-- pg_bigm-less databases record a no-op and keep this fallback from 142.
DROP INDEX CONCURRENTLY IF EXISTS idx_project_description_trgm;
