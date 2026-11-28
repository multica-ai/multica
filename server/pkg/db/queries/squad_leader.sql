-- name: ListSquadsLedByUser :many
-- Active squads whose leader is the given workspace member. Used to block
-- member removal / workspace leave until leadership rotates first.
SELECT * FROM squad
WHERE workspace_id = $1
  AND leader_type = 'member'
  AND leader_id = $2
  AND archived_at IS NULL
ORDER BY created_at ASC;
