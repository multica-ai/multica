-- MUL-11574: retire feedback's legacy foreign key to workspace (MUL-11569).
-- It set workspace_id to NULL; workspace teardown now detaches feedback itself,
-- and CreateFeedback stores NULL for a workspace that is gone. The drop runs
-- alone so it holds workspace only for its own catalog update (see 908).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE feedback DROP CONSTRAINT IF EXISTS feedback_workspace_id_fkey;
