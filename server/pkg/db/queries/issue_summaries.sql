-- name: ListIssueSummariesByIDsOrNumbers :many
WITH matched AS (
  SELECT i.id, i.workspace_id, i.number, i.title, i.status, i.priority,
         i.assignee_type, i.assignee_id, i.project_id, i.revision
  FROM issue i
  WHERE i.workspace_id = sqlc.arg('workspace_id')
    AND cardinality(sqlc.arg('ids')::uuid[]) > 0
    AND i.id = ANY(sqlc.arg('ids')::uuid[])
  UNION
  SELECT i.id, i.workspace_id, i.number, i.title, i.status, i.priority,
         i.assignee_type, i.assignee_id, i.project_id, i.revision
  FROM issue i
  WHERE i.workspace_id = sqlc.arg('workspace_id')
    AND cardinality(sqlc.arg('numbers')::int4[]) > 0
    AND i.number = ANY(sqlc.arg('numbers')::int4[])
)
SELECT m.id, m.workspace_id, m.number, m.title, m.status, m.priority,
       m.assignee_type, m.assignee_id, m.project_id, m.revision,
       w.issue_prefix, w.name AS workspace_name,
       COALESCE(s.category, '')::text AS status_raw_category,
       COALESCE(s.name, '')::text AS status_raw_name
FROM matched m
JOIN workspace w ON w.id = m.workspace_id
LEFT JOIN issue_status s
  ON s.workspace_id = m.workspace_id AND s.key = m.status
WHERE (
  sqlc.narg('hidden_project_ids')::uuid[] IS NULL
  OR NOT (COALESCE(m.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[]))
);
