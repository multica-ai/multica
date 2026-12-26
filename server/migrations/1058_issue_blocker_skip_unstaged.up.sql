-- An issue without a stage has no stage relation, but the view still read all
-- of its siblings to find that out: "s.stage < i.stage" is only a filter on the
-- rows idx_issue_workspace_parent returns. Requiring both stages up front stops
-- at the issue itself, from either side. "<" already rejects a NULL stage, so
-- the rows are the same as in 762 (MUL-12363).
--
-- Replacing the view waits for the queries reading it, and new ones queue
-- behind that wait, so give up early; a retry is safe.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

CREATE OR REPLACE VIEW effective_issue_blocker AS
 SELECT b.workspace_id,b.issue_id,b.blocker_issue_id,'manual'::text AS via
 FROM issue_blocker b
 WHERE NOT EXISTS(SELECT 1 FROM issue i JOIN issue s ON s.workspace_id=i.workspace_id
  AND s.parent_issue_id=i.parent_issue_id AND s.stage<i.stage
  WHERE i.workspace_id=b.workspace_id AND i.id=b.issue_id AND s.id=b.blocker_issue_id
  AND i.stage IS NOT NULL AND s.stage IS NOT NULL)
 UNION ALL
 SELECT i.workspace_id,i.id,s.id,'stage'::text
 FROM issue i JOIN issue s ON s.workspace_id=i.workspace_id
  AND s.parent_issue_id=i.parent_issue_id AND s.stage<i.stage
 WHERE i.parent_issue_id IS NOT NULL AND i.stage IS NOT NULL AND s.stage IS NOT NULL;
