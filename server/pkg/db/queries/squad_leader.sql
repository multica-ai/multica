-- name: ListSquadsLedByUser :many
-- Active squads whose leader is the given workspace member. Used to block
-- member removal / workspace leave until leadership rotates first.
SELECT * FROM squad
WHERE workspace_id = $1
  AND leader_type = 'member'
  AND leader_id = $2
  AND archived_at IS NULL
ORDER BY created_at ASC;

-- name: HasUnreadSquadDispatchItem :one
-- Merge key for dispatch requests: one live (unread, unarchived) row per
-- (member leader, squad issue). Re-triggers merge into it instead of
-- stacking duplicates.
SELECT EXISTS (
    SELECT 1
      FROM inbox_item
     WHERE workspace_id = $1
       AND recipient_type = 'member'
       AND recipient_id = $2
       AND type = 'squad_dispatch_requested'
       AND issue_id = $3
       AND read = false
       AND archived = false
)::bool;

-- name: MarkSquadDispatchItemsRead :execrows
-- The dispatch loop closes when the issue leaves the squad (leader dispatched
-- it or took it directly); the live request rows complete at that point.
UPDATE inbox_item
SET read = true
WHERE workspace_id = $1
  AND type = 'squad_dispatch_requested'
  AND issue_id = $2
  AND read = false;
