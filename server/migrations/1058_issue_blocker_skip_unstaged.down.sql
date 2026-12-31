SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

-- As in 762.
CREATE OR REPLACE VIEW effective_issue_blocker AS
 SELECT b.workspace_id,b.issue_id,b.blocker_issue_id,'manual'::text AS via
 FROM issue_blocker b
 WHERE NOT EXISTS(SELECT 1 FROM issue i JOIN issue s ON s.workspace_id=i.workspace_id
  AND s.parent_issue_id=i.parent_issue_id AND s.stage<i.stage
  WHERE i.workspace_id=b.workspace_id AND i.id=b.issue_id AND s.id=b.blocker_issue_id)
 UNION ALL
 SELECT i.workspace_id,i.id,s.id,'stage'::text
 FROM issue i JOIN issue s ON s.workspace_id=i.workspace_id
  AND s.parent_issue_id=i.parent_issue_id AND s.stage<i.stage
 WHERE i.parent_issue_id IS NOT NULL;
