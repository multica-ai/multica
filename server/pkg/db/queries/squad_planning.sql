-- Squad planning view (F9): the squad's open assigned issues plus one level
-- of children, served as one aggregate for the planning section. Done
-- children stay in the payload so the tree shows progress; done parents drop
-- out (the recent-work section owns completed history).

-- name: ListSquadPlanningParents :many
SELECT i.id, i.number, i.title, i.status, i.assignee_type, i.assignee_id,
       i.stage, i.due_date, i.position, i.created_at, i.updated_at
FROM issue i
WHERE i.workspace_id = $1
  AND i.assignee_type = 'squad'
  AND i.assignee_id = $2
  AND NOT (
    i.status IN ('done', 'cancelled')
    OR EXISTS (
      SELECT 1 FROM issue_status s
      WHERE s.workspace_id = i.workspace_id AND s.key = i.status
        AND s.category IN ('done', 'closed')
    )
  )
ORDER BY i.stage NULLS FIRST, i.position ASC, i.number ASC;

-- name: ListSquadPlanningChildren :many
-- One level of children under the squad's open assigned issues. The join
-- double-checks the parent's squad assignment so a child re-parented between
-- the two queries can never leak another squad's plan.
SELECT ci.id, ci.parent_issue_id, ci.number, ci.title, ci.status,
       ci.assignee_type, ci.assignee_id, ci.stage, ci.due_date, ci.position,
       ci.created_at, ci.updated_at
FROM issue ci
JOIN issue p ON p.id = ci.parent_issue_id AND p.workspace_id = ci.workspace_id
WHERE p.workspace_id = $1
  AND p.assignee_type = 'squad'
  AND p.assignee_id = $2
ORDER BY ci.parent_issue_id, ci.stage NULLS FIRST, ci.position ASC, ci.number ASC;
