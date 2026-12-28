CREATE OR REPLACE VIEW effective_issue_blocker AS
 SELECT b.workspace_id,b.issue_id,b.blocker_issue_id,'manual'::text AS via
 FROM issue_blocker b
 UNION ALL
 SELECT i.workspace_id,i.id,s.id,'stage'::text
 FROM issue i JOIN issue s ON s.workspace_id=i.workspace_id
  AND s.parent_issue_id=i.parent_issue_id AND s.stage<i.stage
 WHERE i.parent_issue_id IS NOT NULL
AND NOT EXISTS(SELECT 1 FROM issue_blocker m WHERE m.workspace_id=i.workspace_id AND m.issue_id=i.id AND m.blocker_issue_id=s.id);
