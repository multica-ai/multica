-- name: ListMemberImportSources :many
-- Workspaces whose members the user may import into the target: the user
-- manages them, and they are not the target itself. candidate_count counts
-- the non-guest members not yet in the target.
SELECT w.id, w.name, w.slug,
       (
           SELECT count(*)
           FROM member sm
           WHERE sm.workspace_id = w.id
             AND sm.role IN ('owner', 'admin', 'member')
             AND NOT EXISTS (
                 SELECT 1 FROM member tm
                 WHERE tm.workspace_id = sqlc.arg(target_workspace_id)::uuid
                   AND tm.user_id = sm.user_id
             )
       )::bigint AS candidate_count
FROM member m
JOIN workspace w ON w.id = m.workspace_id
WHERE m.user_id = sqlc.arg(user_id)::uuid
  AND m.role IN ('owner', 'admin')
  AND w.id <> sqlc.arg(target_workspace_id)::uuid
ORDER BY w.name ASC, w.id ASC;

-- name: ListMemberImportCandidates :many
-- Non-guest members of the source workspace who are not members of the
-- target. Guests are left out: their access is scoped to the source's
-- projects.
SELECT m.user_id, m.role AS source_role,
       u.name AS user_name, u.email AS user_email, u.avatar_url AS user_avatar_url
FROM member m
JOIN "user" u ON u.id = m.user_id
WHERE m.workspace_id = sqlc.arg(source_workspace_id)::uuid
  AND m.role IN ('owner', 'admin', 'member')
  AND NOT EXISTS (
      SELECT 1 FROM member t
      WHERE t.workspace_id = sqlc.arg(target_workspace_id)::uuid
        AND t.user_id = m.user_id
  )
ORDER BY u.name ASC, m.user_id ASC;
