-- MUL-11574: retire project's legacy foreign key to workspace (MUL-11569). The
-- drop runs alone so it holds workspace only for its own catalog update (see
-- 908).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE project DROP CONSTRAINT IF EXISTS project_workspace_id_fkey;
