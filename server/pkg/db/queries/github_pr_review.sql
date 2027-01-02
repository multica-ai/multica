-- name: ListLinkedIssuesForGitHubPR :many
-- Resolves every linked Multica issue across workspaces bound to a GitHub App
-- installation. Unlinked PRs return zero rows immediately.
SELECT
    sqlc.embed(w),
    sqlc.embed(i),
    pr.id AS pull_request_id,
    pr.state AS pr_state,
    pr.html_url AS pr_html_url,
    COALESCE(pr.author_login, '')::text AS pr_author_login
FROM github_installation gi
JOIN workspace w ON w.id = gi.workspace_id
JOIN github_pull_request pr
  ON pr.workspace_id = gi.workspace_id
 AND lower(pr.repo_owner) = lower(@repo_owner)
 AND lower(pr.repo_name) = lower(@repo_name)
 AND pr.pr_number = @pr_number
JOIN issue_pull_request ipr ON ipr.pull_request_id = pr.id
JOIN issue i ON i.id = ipr.issue_id AND i.workspace_id = pr.workspace_id
WHERE gi.installation_id = @installation_id
ORDER BY gi.created_at ASC, gi.id ASC, i.created_at ASC, i.id ASC;

-- name: CreateGitHubPRReviewDelivery :one
INSERT INTO github_pr_review_delivery (
    id, workspace_id, issue_id, pull_request_id, event_type, github_event_id, comment_id
) VALUES (
    @id, @workspace_id, @issue_id, @pull_request_id, @event_type, @github_event_id, @comment_id
)
ON CONFLICT (issue_id, event_type, github_event_id) DO NOTHING
RETURNING *;
