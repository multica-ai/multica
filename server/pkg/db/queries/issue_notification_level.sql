-- name: GetIssueNotificationLevel :one
SELECT COALESCE((
    SELECT level FROM issue_notification_level
    WHERE workspace_id = $1 AND issue_id = $2 AND user_id = $3
), 'default')::text AS level;

-- name: SetIssueNotificationLevel :execrows
-- Fence the insert against workspace/issue deletion and membership revocation.
INSERT INTO issue_notification_level (workspace_id, issue_id, user_id, level)
SELECT w.id, i.id, m.user_id, sqlc.arg(level)::text
FROM workspace w
JOIN issue i ON i.workspace_id = w.id
JOIN member m ON m.workspace_id = w.id
WHERE w.id = sqlc.arg(workspace_id) AND i.id = sqlc.arg(issue_id)
  AND m.user_id = sqlc.arg(user_id)
FOR KEY SHARE OF w, i, m
ON CONFLICT (issue_id, user_id) DO UPDATE SET level = EXCLUDED.level
WHERE issue_notification_level.workspace_id = EXCLUDED.workspace_id;

-- name: ResetIssueNotificationLevel :exec
DELETE FROM issue_notification_level
WHERE workspace_id = $1 AND issue_id = $2 AND user_id = $3;

-- name: ListIssueDeliverySubscribers :many
-- Fetch any overrides together with the subscriptions. Never expose personal
-- choices through the public list of subscribers.
SELECT s.user_id, s.reason, COALESCE(l.level, 'default')::text AS level
FROM issue_subscriber s
LEFT JOIN issue_notification_level l
  ON l.workspace_id = sqlc.arg(workspace_id) AND l.issue_id = s.issue_id AND l.user_id = s.user_id
WHERE s.issue_id = sqlc.arg(issue_id) AND s.user_type = 'member' AND s.unsubscribed_at IS NULL;
