-- name: ReserveFeishuIssueTopic :one
INSERT INTO feishu_issue_topic (issue_id, installation_id, binding_generation, chat_id)
SELECT i.id, ci.id, COALESCE(ci.config->>'binding_generation', ''), sqlc.arg('chat_id')
FROM issue i
JOIN channel_installation ci ON ci.workspace_id = i.workspace_id
JOIN workspace w ON w.id = i.workspace_id
WHERE i.id = sqlc.arg('issue_id')
  AND ci.id = sqlc.arg('installation_id')
  AND ci.channel_type = 'feishu' AND ci.status = 'active'
  AND w.settings @> '{"feishu_issue_thread":{"enabled":true}}'::jsonb
ON CONFLICT (issue_id) DO NOTHING
RETURNING *;

-- name: GetFeishuIssueTopic :one
SELECT t.* FROM feishu_issue_topic t
JOIN issue i ON i.id = t.issue_id
JOIN workspace w ON w.id = i.workspace_id
WHERE t.issue_id = sqlc.arg('issue_id')
  AND w.settings @> '{"feishu_issue_thread":{"enabled":true}}'::jsonb;

-- name: SetFeishuIssueTopicRoot :exec
UPDATE feishu_issue_topic
SET root_message_id = sqlc.arg('root_message_id')
WHERE issue_id = sqlc.arg('issue_id') AND root_message_id IS NULL;

-- name: ConfirmFeishuIssueTopicRoot :exec
UPDATE feishu_issue_topic SET root_confirmed = true
WHERE issue_id = $1 AND root_message_id IS NOT NULL;

-- name: GetFeishuIssueTopicForAgent :one
SELECT t.* FROM feishu_issue_topic t
JOIN issue i ON i.id = t.issue_id
JOIN workspace w ON w.id = i.workspace_id
JOIN channel_installation ci ON ci.id = t.installation_id AND ci.workspace_id = i.workspace_id
WHERE t.issue_id = sqlc.arg('issue_id') AND i.workspace_id = sqlc.arg('workspace_id')
  AND ci.agent_id = sqlc.arg('agent_id') AND ci.channel_type = 'feishu' AND ci.status = 'active'
  AND t.binding_generation = COALESCE(ci.config->>'binding_generation', '')
  AND t.root_confirmed AND w.settings @> '{"feishu_issue_thread":{"enabled":true}}'::jsonb;
