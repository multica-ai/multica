-- name: ListStageOrder :many
-- The board only needs IDs, never the contents of every sibling.
SELECT i.id FROM issue i
LEFT JOIN issue_stage_order o ON o.issue_id = i.id
WHERE i.workspace_id = sqlc.arg(workspace_id)
  AND i.parent_issue_id = ANY(sqlc.arg(parent_ids)::uuid[])
  AND i.stage IS NOT NULL
  AND (sqlc.narg(hidden_project_ids)::uuid[] IS NULL
       OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg(hidden_project_ids)::uuid[])))
ORDER BY i.parent_issue_id, COALESCE(o.slot, i.number), i.number, i.id;

-- name: LockStageOrderParent :one
-- A separate statement gives the next read a fresh snapshot after waiting
-- for another move. Key-share locks taken by child creation remain compatible.
SELECT project_id FROM issue
WHERE workspace_id = $1 AND id = $2
FOR NO KEY UPDATE;

-- name: LockStageSiblings :many
-- Protect membership and project visibility through the write. Include
-- hidden siblings so moving one visible row preserves all other pairs.
SELECT i.id, i.project_id, i.number FROM issue i
LEFT JOIN issue_stage_order o ON o.issue_id = i.id
WHERE i.workspace_id = $1 AND i.parent_issue_id = $2 AND i.stage = $3
ORDER BY COALESCE(o.slot, i.number), i.number, i.id
FOR SHARE OF i;

-- name: SaveStageOrder :exec
-- Assign the stage's original number slots to the permuted IDs in one
-- write. No fractional ranks, no midpoint exhaustion on repeated inserts.
INSERT INTO issue_stage_order (issue_id, slot)
SELECT unnest(sqlc.arg(ids)::uuid[]), unnest(sqlc.arg(slots)::integer[])
ON CONFLICT (issue_id) DO UPDATE SET slot = EXCLUDED.slot
WHERE issue_stage_order.slot <> EXCLUDED.slot;
