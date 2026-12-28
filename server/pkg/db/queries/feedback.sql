-- name: CreateFeedback :one
-- Takes the workspace write fence (see LockWorkspaceForDelete) without making
-- it a condition: feedback outlives its workspace, which teardown detaches
-- (DeleteWorkspaceAdministration), so feedback naming a workspace that is gone
-- is kept with no workspace, as if it had been written just before.
INSERT INTO feedback (user_id, workspace_id, message, metadata)
VALUES (
    $1,
    (SELECT workspace.id FROM workspace WHERE workspace.id = sqlc.narg(workspace_id) FOR KEY SHARE),
    $2, $3
)
RETURNING *;

-- name: CountRecentFeedbackByUser :one
SELECT count(*) FROM feedback
WHERE user_id = $1 AND created_at > now() - interval '1 hour';
