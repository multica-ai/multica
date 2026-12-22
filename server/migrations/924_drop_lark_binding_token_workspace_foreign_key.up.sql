-- MUL-11574: retire lark_binding_token's legacy foreign key to workspace (MUL-11569). The
-- drop runs alone so it holds workspace only for its own catalog update (see
-- 908).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE lark_binding_token DROP CONSTRAINT IF EXISTS lark_binding_token_workspace_id_fkey;
