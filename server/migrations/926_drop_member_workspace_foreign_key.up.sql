-- MUL-11574: retire member's legacy foreign key to workspace (MUL-11569). The
-- drop runs alone so it holds workspace only for its own catalog update (see
-- 908).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE member DROP CONSTRAINT IF EXISTS member_workspace_id_fkey;
