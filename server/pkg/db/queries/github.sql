-- =====================
-- GitHub Installation
-- =====================

-- name: ListGitHubInstallationsByWorkspace :many
SELECT * FROM github_installation
WHERE workspace_id = $1
ORDER BY created_at ASC;

-- name: ListGitHubInstallationsWithConnectedBy :many
-- Only disclose the connector's display name while they belong to this workspace.
SELECT sqlc.embed(gi), COALESCE(u.name, '')::text AS connected_by
FROM github_installation gi
LEFT JOIN member m ON m.user_id = gi.connected_by_id AND m.workspace_id = gi.workspace_id
LEFT JOIN "user" u ON u.id = m.user_id
WHERE gi.workspace_id = $1
ORDER BY gi.created_at ASC;

-- name: ListGitHubInstallationsByInstallationID :many
-- One installation_id can be bound to several workspaces; webhook routing lists
-- every binding and fans the event out to each bound workspace. Ordered oldest
-- first so processing is deterministic and replay-stable.
SELECT * FROM github_installation
WHERE installation_id = $1
ORDER BY created_at ASC, id ASC;

-- name: GetGitHubInstallationByID :one
SELECT * FROM github_installation
WHERE id = $1;

-- name: CreateGitHubInstallation :one
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO github_installation (
    workspace_id, installation_id, account_login, account_type, account_avatar_url, connected_by_id
)
SELECT
    $1, $2, $3, $4, sqlc.narg('account_avatar_url'), sqlc.narg('connected_by_id')
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
ON CONFLICT (workspace_id, installation_id) DO UPDATE SET
    account_login = EXCLUDED.account_login,
    account_type = EXCLUDED.account_type,
    account_avatar_url = EXCLUDED.account_avatar_url,
    connected_by_id = EXCLUDED.connected_by_id,
    updated_at = now()
RETURNING *;

-- name: DeleteGitHubInstallation :exec
DELETE FROM github_installation WHERE id = $1 AND workspace_id = $2;

-- name: DeleteGitHubInstallationByInstallationID :many
-- GitHub-side uninstall/suspend removes trust in the installation entirely, so
-- drop every workspace binding. Returns one row per deleted binding so the
-- handler can broadcast to each affected workspace.
DELETE FROM github_installation WHERE installation_id = $1
RETURNING id, workspace_id;

-- name: UpdateGitHubInstallationAccountByInstallationID :many
-- Refresh the GitHub account display metadata across every workspace binding of
-- an installation (fired by installation.created/new_permissions_accepted/
-- unsuspend). Leaves workspace_id and connected_by_id untouched.
UPDATE github_installation
SET account_login = $2,
    account_type = $3,
    account_avatar_url = sqlc.narg('account_avatar_url'),
    updated_at = now()
WHERE installation_id = $1
RETURNING *;

-- name: UpsertPendingGitHubInstallation :one
INSERT INTO github_pending_installation (
    installation_id, account_login, account_type, account_avatar_url
) VALUES (
    $1, $2, $3, sqlc.narg('account_avatar_url')
)
ON CONFLICT (installation_id) DO UPDATE SET
    account_login = EXCLUDED.account_login,
    account_type = EXCLUDED.account_type,
    account_avatar_url = EXCLUDED.account_avatar_url,
    updated_at = now()
RETURNING *;

-- name: DeletePendingGitHubInstallation :exec
DELETE FROM github_pending_installation WHERE installation_id = $1;

-- name: GetPendingGitHubInstallation :one
SELECT * FROM github_pending_installation WHERE installation_id = $1
;

-- =====================
-- GitHub Pull Request
-- =====================

-- name: UpsertGitHubPullRequest :one
-- mergeable_state has three-state semantics on UPDATE:
--   1. clear_mergeable_state=true → write NULL (state-changing actions like
--      opened/synchronize/reopened/edited(base) invalidate the prior verdict).
--   2. clear_mergeable_state=false, mergeable_state non-null → write the value.
--   3. clear_mergeable_state=false, mergeable_state null → preserve existing
--      column. Metadata events (labeled/assigned/etc.) ship payloads without
--      mergeability, and silently clobbering a known clean/dirty would lose
--      information that GitHub only re-computes lazily.
-- INSERT path always writes the incoming value (NULL acceptable for a new row).
--
-- A GitHub App can always take over a locally synced PR (installation_id = 0).
-- Otherwise, older deliveries return no row so the handler skips link and status changes.
-- On timestamp ties, reject only regressions from merged so post-merge edits apply.
-- It also returns no row once the workspace is gone: the insert takes the
-- workspace write fence (see LockWorkspaceForDelete).
INSERT INTO github_pull_request (
    workspace_id, installation_id, repo_owner, repo_name, pr_number,
    title, state, html_url, branch, author_login, author_avatar_url,
    merged_at, closed_at, pr_created_at, pr_updated_at,
    head_sha, mergeable_state,
    additions, deletions, changed_files
)
SELECT
    $1, $2, $3, $4, $5,
    $6, $7, $8, sqlc.narg('branch'), sqlc.narg('author_login'), sqlc.narg('author_avatar_url'),
    sqlc.narg('merged_at'), sqlc.narg('closed_at'), $9, $10,
    $11, sqlc.narg('mergeable_state'),
    $12, $13, $14
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
ON CONFLICT (workspace_id, repo_owner, repo_name, pr_number) DO UPDATE SET
    installation_id = EXCLUDED.installation_id,
    title = EXCLUDED.title,
    state = EXCLUDED.state,
    html_url = EXCLUDED.html_url,
    branch = EXCLUDED.branch,
    author_login = EXCLUDED.author_login,
    author_avatar_url = EXCLUDED.author_avatar_url,
    merged_at = EXCLUDED.merged_at,
    closed_at = EXCLUDED.closed_at,
    pr_updated_at = EXCLUDED.pr_updated_at,
    head_sha = EXCLUDED.head_sha,
    mergeable_state = CASE
        WHEN COALESCE(sqlc.narg('clear_mergeable_state')::boolean, FALSE) THEN NULL
        WHEN EXCLUDED.mergeable_state IS NOT NULL THEN EXCLUDED.mergeable_state
        ELSE github_pull_request.mergeable_state
    END,
    additions     = EXCLUDED.additions,
    deletions     = EXCLUDED.deletions,
    changed_files = EXCLUDED.changed_files,
    updated_at = now()
WHERE EXCLUDED.pr_updated_at > github_pull_request.pr_updated_at
   OR (
       EXCLUDED.pr_updated_at = github_pull_request.pr_updated_at
       AND (github_pull_request.state <> 'merged' OR EXCLUDED.state = 'merged')
   )
   OR (github_pull_request.installation_id = 0 AND EXCLUDED.installation_id > 0)
RETURNING *;

-- name: UpsertLocalGitHubPullRequest :one
-- Atomic local-gh PR upsert (installation_id = 0). Never overwrites a row
-- owned by a connected GitHub App installation (installation_id > 0), and on
-- conflict with an already-linked local PR requires the calling daemon owner
-- to have linked/synced that PR themselves so one member cannot mutate or
-- merge-close another member's local PR. Returns no row when unauthorized,
-- App-managed, or older than the stored update. On equal timestamps, a delayed
-- pre-merge payload cannot undo a merged row, while edits of the merged PR are
-- still accepted — matching UpsertGitHubPullRequest.
INSERT INTO github_pull_request (
    workspace_id, installation_id, repo_owner, repo_name, pr_number,
    title, state, html_url, branch, author_login, author_avatar_url,
    merged_at, closed_at, pr_created_at, pr_updated_at,
    head_sha, mergeable_state,
    additions, deletions, changed_files,
    local_reporter_id, local_merged_head_sha
)
SELECT
    $1, 0, $2, $3, $4,
    $5, $6, $7, sqlc.narg('branch'), sqlc.narg('author_login'), sqlc.narg('author_avatar_url'),
    sqlc.narg('merged_at'), sqlc.narg('closed_at'), $8, $9,
    $10, NULL,
    $11, $12, $13,
    sqlc.arg('owner_id'), CASE WHEN $6 = 'merged' THEN $10 END
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
ON CONFLICT (workspace_id, repo_owner, repo_name, pr_number) DO UPDATE SET
    title = EXCLUDED.title,
    state = EXCLUDED.state,
    html_url = EXCLUDED.html_url,
    branch = EXCLUDED.branch,
    author_login = EXCLUDED.author_login,
    author_avatar_url = EXCLUDED.author_avatar_url,
    merged_at = EXCLUDED.merged_at,
    closed_at = EXCLUDED.closed_at,
    pr_updated_at = EXCLUDED.pr_updated_at,
    head_sha = EXCLUDED.head_sha,
    additions     = EXCLUDED.additions,
    deletions     = EXCLUDED.deletions,
    changed_files = EXCLUDED.changed_files,
    local_reporter_id = EXCLUDED.local_reporter_id,
    local_merged_head_sha = EXCLUDED.local_merged_head_sha,
    updated_at = now()
WHERE github_pull_request.installation_id = 0
  AND (EXCLUDED.pr_updated_at > github_pull_request.pr_updated_at
       OR (EXCLUDED.pr_updated_at = github_pull_request.pr_updated_at
           AND (github_pull_request.state <> 'merged' OR EXCLUDED.state = 'merged')))
  AND (
      EXISTS (
          SELECT 1 FROM issue_pull_request ipr
          WHERE ipr.pull_request_id = github_pull_request.id
            AND ipr.linked_by_id = sqlc.arg('owner_id')
      )
      OR NOT EXISTS (
          SELECT 1 FROM issue_pull_request ipr
          WHERE ipr.pull_request_id = github_pull_request.id
      )
  )
RETURNING *;

-- name: GetGitHubPullRequest :one
SELECT * FROM github_pull_request
WHERE workspace_id = $1 AND repo_owner = $2 AND repo_name = $3 AND pr_number = $4;

-- name: ListPullRequestsByIssue :many
-- Returns the issue's linked PRs with the GitHub API snapshot (MUL-5265): the
-- mergeability verdict, the CI rollup, and per-check counts for the PR's
-- CURRENT snapshot head SHA. Checks are aggregated from
-- github_pull_request_check_run — the run-level snapshot written by the API
-- refresh pipeline — NOT the legacy suite-level webhook aggregation, which is
-- removed. The `issue_prs` CTE narrows to this issue's PR ids first so the
-- aggregation only touches check rows for those PRs. Rows for an OLD head are
-- excluded by the snapshot_head_sha filter. Every link row is a delivery PR:
-- the webhook links an identifier it read from the PR title or branch name, and
-- a member can link one by hand (linked_by_type = 'member'). MUL-7429.
WITH issue_prs AS (
    SELECT pr.id, pr.snapshot_head_sha
    FROM github_pull_request pr
    JOIN issue_pull_request ipr ON ipr.pull_request_id = pr.id
    WHERE ipr.issue_id = sqlc.arg('issue_id')
),
checks AS (
    SELECT
        cr.pr_id,
        COUNT(*)::bigint AS total,
        SUM(CASE WHEN cr.status = 'completed' AND cr.conclusion IN
                ('failure','cancelled','timed_out','action_required','startup_failure','stale','error')
            THEN 1 ELSE 0 END)::bigint AS failed,
        SUM(CASE WHEN cr.status = 'completed' AND cr.conclusion IN
                ('success','neutral','skipped')
            THEN 1 ELSE 0 END)::bigint AS passed,
        SUM(CASE WHEN cr.status <> 'completed' OR cr.conclusion IS NULL
            THEN 1 ELSE 0 END)::bigint AS running,
        COALESCE(
            array_agg(cr.name) FILTER (WHERE cr.status = 'completed' AND cr.conclusion IN
                ('failure','cancelled','timed_out','action_required','startup_failure','stale','error')),
            '{}'
        )::text[] AS failed_names
    FROM github_pull_request_check_run cr
    JOIN issue_prs ip ON ip.id = cr.pr_id
    WHERE cr.head_sha = ip.snapshot_head_sha AND ip.snapshot_head_sha <> ''
    GROUP BY cr.pr_id
)
SELECT
    pr.id, pr.workspace_id, pr.installation_id, pr.repo_owner, pr.repo_name,
    pr.pr_number, pr.title, pr.state, pr.html_url, pr.branch, pr.author_login,
    pr.author_avatar_url, pr.merged_at, pr.closed_at, pr.pr_created_at,
    pr.pr_updated_at, pr.head_sha, pr.mergeable_state,
    pr.additions, pr.deletions, pr.changed_files,
    pr.api_mergeable, pr.api_merge_state_status, pr.checks_rollup_state,
    pr.snapshot_head_sha, pr.snapshot_fetched_at,
    pr.created_at, pr.updated_at,
    COALESCE(ipr.linked_by_type, 'system')::text AS linked_by_type,
    COALESCE(c.total, 0)::bigint   AS checks_total,
    COALESCE(c.passed, 0)::bigint  AS checks_passed,
    COALESCE(c.failed, 0)::bigint  AS checks_failed,
    COALESCE(c.running, 0)::bigint AS checks_running,
    COALESCE(c.failed_names, '{}')::text[] AS failed_check_names
FROM github_pull_request pr
JOIN issue_pull_request ipr ON ipr.pull_request_id = pr.id
LEFT JOIN checks c ON c.pr_id = pr.id
WHERE ipr.issue_id = sqlc.arg('issue_id')
ORDER BY pr.pr_created_at DESC;

-- name: ListIssuePullRequestSummaries :many
-- Every issue -> PR link in the workspace, GitHub and self-hosted providers
-- together, newest first. Carries only what an issue card or row needs to
-- render a PR chip (no CI/merge snapshot). Backs the workspace wide "Pull
-- requests" display option on board / list / table views. Links on issues in
-- private projects the caller cannot see are left out, as in the issue lists.
SELECT
    ipr.issue_id,
    pr.id, 'github'::text AS provider, pr.repo_owner, pr.repo_name,
    pr.pr_number, pr.title, pr.state, pr.html_url, pr.pr_created_at
FROM github_pull_request pr
JOIN issue_pull_request ipr ON ipr.pull_request_id = pr.id
JOIN issue i ON i.id = ipr.issue_id
WHERE pr.workspace_id = sqlc.arg('workspace_id')
  AND i.workspace_id = sqlc.arg('workspace_id')
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
UNION ALL
SELECT
    ipr.issue_id,
    pr.id, pr.provider, pr.repo_owner, pr.repo_name,
    pr.pr_number, pr.title, pr.state, pr.html_url, pr.pr_created_at
FROM vcs_pull_request pr
JOIN issue_vcs_pull_request ipr ON ipr.pull_request_id = pr.id
JOIN issue i ON i.id = ipr.issue_id
WHERE pr.workspace_id = sqlc.arg('workspace_id')
  AND i.workspace_id = sqlc.arg('workspace_id')
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
ORDER BY pr_created_at DESC;

-- name: ListWorkspacePullRequests :many
-- Only the overview needs issue context and current-head CI. Keep these
-- joins out of the board/list chip query, and filter links before grouping.
WITH links AS (
    SELECT ipr.issue_id, pr.id, 'github'::text AS provider, pr.repo_owner,
           pr.repo_name, pr.pr_number, pr.title, pr.state, pr.html_url,
           pr.author_login, pr.pr_updated_at, pr.installation_id, pr.head_sha,
           pr.snapshot_head_sha, pr.snapshot_fetched_at, pr.checks_rollup_state,
           0::bigint AS failed, 0::bigint AS passed, 0::bigint AS pending
    FROM github_pull_request pr
    JOIN issue_pull_request ipr ON ipr.pull_request_id = pr.id
    WHERE pr.workspace_id = sqlc.arg('workspace_id')
    UNION ALL
    SELECT ipr.issue_id, pr.id, pr.provider, pr.repo_owner,
           pr.repo_name, pr.pr_number, pr.title, pr.state, pr.html_url,
           pr.author_login, pr.pr_updated_at, 0, pr.head_sha, '', NULL, NULL,
           COUNT(*) FILTER (WHERE cs.state = 'failed'),
           COUNT(*) FILTER (WHERE cs.state = 'passed'),
           COUNT(*) FILTER (WHERE cs.state = 'pending')
    FROM vcs_pull_request pr
    JOIN issue_vcs_pull_request ipr ON ipr.pull_request_id = pr.id
    LEFT JOIN vcs_commit_status cs ON cs.connection_id = pr.connection_id
        AND cs.sha = pr.head_sha AND pr.head_sha <> ''
    WHERE pr.workspace_id = sqlc.arg('workspace_id')
    GROUP BY pr.id, ipr.issue_id
)
SELECT l.*, i.number AS issue_number, i.title AS issue_title,
       i.project_id, p.title AS project_title, i.assignee_type, i.assignee_id
FROM links l
JOIN issue i ON i.id = l.issue_id
LEFT JOIN project p ON p.id = i.project_id AND p.workspace_id = i.workspace_id
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
ORDER BY l.pr_updated_at DESC, l.provider, l.id, i.number;

-- name: GetIssueReviewHeadSha :one
-- Returns the head SHA of the commit currently "under review" for an issue:
-- the most-recently-updated linked PR that still has an open/draft state and a
-- non-empty head_sha. Used by the reviewer-loop dedup (TEN-356) so a pending
-- review task pinned to an old head does not satisfy a request after HEAD
-- advanced. Prefers in-flight PRs (open/draft) over merged/closed ones so a
-- stale merged sibling can't shadow the live review target; falls back to the
-- newest linked PR with a head_sha when none are open. Returns no rows (empty
-- string) when the issue has no linked PR — callers treat that as "no SHA key"
-- and dedup on (issue_id, agent_id) alone, preserving pre-TEN-356 behavior.
--
-- Spans both GitHub and self-hosted VCS PRs: a self-hosted PR pushing a new
-- commit must move the dedup head SHA the same way a GitHub PR does, otherwise
-- a fresh review round could be merged away against a stale key.
SELECT head_sha FROM (
    SELECT pr.head_sha AS head_sha, pr.state AS state, pr.pr_updated_at AS pr_updated_at
    FROM github_pull_request pr
    JOIN issue_pull_request ipr ON ipr.pull_request_id = pr.id
    WHERE ipr.issue_id = $1 AND pr.head_sha <> ''
    UNION ALL
    SELECT pr.head_sha AS head_sha, pr.state AS state, pr.pr_updated_at AS pr_updated_at
    FROM vcs_pull_request pr
    JOIN issue_vcs_pull_request ipr ON ipr.pull_request_id = pr.id
    WHERE ipr.issue_id = $1 AND pr.head_sha <> ''
) combined
ORDER BY (state IN ('open', 'draft')) DESC, pr_updated_at DESC
LIMIT 1;

-- name: ListIssueIDsForPullRequest :many
SELECT issue_id FROM issue_pull_request
WHERE pull_request_id = $1;

-- =====================
-- Issue ↔ Pull Request link
-- =====================

-- name: LinkIssueToPullRequest :execrows
-- Automatic link from a PR title, branch, or closing keyword. Returns 1 only
-- when the link is new, so the webhook evaluates the merge automation on the
-- link event and not on every redelivery. An existing link (automatic or
-- manual) is left untouched. close_intent is no longer read or written
-- (MUL-7726).
--
-- Takes the FOR KEY SHARE lock on the issue that the
-- issue_pull_request.issue_id foreign key used to take (MUL-11573), so a link
-- written while the issue is being deleted waits and then links nothing.
INSERT INTO issue_pull_request (
    issue_id, pull_request_id, linked_by_type, linked_by_id
)
SELECT $1, $2, 'system', NULL
WHERE EXISTS (SELECT 1 FROM issue WHERE issue.id = $1 FOR KEY SHARE)
ON CONFLICT (issue_id, pull_request_id) DO NOTHING;

-- name: LinkIssueToPullRequestWithOwner :execrows
-- Automatic link created by a local-gh daemon sync. Keeps linked_by_type =
-- 'system' so reconcileAutoLinks can clean it up when a PR title/branch stops
-- claiming the issue, while recording the authenticated daemon owner in
-- linked_by_id so only that owner's local daemon polls the PR. Guarded by
-- installation_id = 0 and pr_updated_at so a stale local sync can never link
-- after a GitHub App webhook or newer update has taken over the PR.
INSERT INTO issue_pull_request (
    issue_id, pull_request_id, linked_by_type, linked_by_id
)
SELECT $1, $2, 'system', sqlc.narg('linked_by_id')
WHERE EXISTS (SELECT 1 FROM issue WHERE issue.id = $1 FOR KEY SHARE)
  AND EXISTS (
      SELECT 1 FROM github_pull_request pr
      WHERE pr.id = $2
        AND pr.installation_id = 0
        AND pr.pr_updated_at = sqlc.arg('expected_pr_updated_at')
  )
ON CONFLICT (issue_id, pull_request_id) DO NOTHING;

-- name: UnlinkLocalIssueFromPullRequest :execrows
-- Removes an automatic link during local-gh sync ONLY while the PR row still
-- belongs to local sync (installation_id = 0) at the expected version.
-- Prevents a stale local sync from deleting links written by a GitHub App
-- webhook that took over the PR.
DELETE FROM issue_pull_request
WHERE issue_id = $1
  AND pull_request_id = $2
  AND COALESCE(linked_by_type, 'system') <> 'member'
  AND EXISTS (
      SELECT 1 FROM github_pull_request pr
      WHERE pr.id = $2
        AND pr.installation_id = 0
        AND pr.pr_updated_at = sqlc.arg('expected_pr_updated_at')
  );

-- name: LinkIssueToPullRequestManually :execrows
-- A member linked this PR by hand. Marking an existing automatic link as
-- manual keeps a later title edit from removing it. Returns 1 when the row was
-- inserted or converted.
-- Locks the issue as LinkIssueToPullRequest does.
INSERT INTO issue_pull_request (
    issue_id, pull_request_id, linked_by_type, linked_by_id
)
SELECT $1, $2, 'member', sqlc.narg('linked_by_id')
WHERE EXISTS (SELECT 1 FROM issue WHERE issue.id = $1 FOR KEY SHARE)
ON CONFLICT (issue_id, pull_request_id) DO UPDATE SET
    linked_by_type = 'member',
    linked_by_id = EXCLUDED.linked_by_id
WHERE issue_pull_request.linked_by_type IS DISTINCT FROM 'member';

-- name: ListAutoLinkedIssueIDsForPullRequest :many
-- Issues this PR is linked to automatically. Manual links are not listed: the
-- webhook reconciles only what it created itself.
SELECT issue_id FROM issue_pull_request
WHERE pull_request_id = $1
  AND COALESCE(linked_by_type, 'system') <> 'member';

-- name: UnlinkIssueFromPullRequest :execrows
DELETE FROM issue_pull_request
WHERE issue_id = $1 AND pull_request_id = $2;

-- name: GetGitHubPullRequestInWorkspace :one
SELECT * FROM github_pull_request
WHERE id = $1 AND workspace_id = $2;

-- name: FindGitHubPullRequestByURL :one
-- Resolves a pasted PR URL to a mirrored PR. The caller normalizes the URL to
-- scheme://host/owner/repo/pull/N; html_url is stored in that shape.
SELECT * FROM github_pull_request
WHERE workspace_id = $1
  AND lower(rtrim(html_url, '/')) = lower(sqlc.arg('html_url')::text)
ORDER BY pr_updated_at DESC
LIMIT 1;

-- name: ListLocalSyncedOpenGitHubPRsForOwner :many
-- Open/draft GitHub PRs synced without a GitHub App (installation_id = 0)
-- that are linked to at least one issue in the workspace by the calling
-- daemon's authenticated owner. Filtering happens in SQL before the LIMIT so
-- one member's PRs can never crowd out another's, and the keyset cursor wraps
-- around so persistently failing PRs yield to the rest of the queue.
-- idx_github_pull_request_local_open_workspace (migration 962) serves the PR
-- filter; its predicate must stay identical to the one here (MUL-11712).
WITH owned AS (
    SELECT DISTINCT pr.id, pr.repo_owner, pr.repo_name, pr.pr_number, pr.head_sha
    FROM github_pull_request pr
    JOIN issue_pull_request ipr ON ipr.pull_request_id = pr.id
    WHERE pr.workspace_id = sqlc.arg('workspace_id')
      AND pr.installation_id = 0
      AND pr.state IN ('open', 'draft')
      AND ipr.linked_by_id = sqlc.arg('owner_id')
)
SELECT id, repo_owner, repo_name, pr_number, head_sha
FROM owned
ORDER BY (
    ROW(repo_owner, repo_name, pr_number) >
    ROW(
        sqlc.arg('after_repo_owner')::TEXT,
        sqlc.arg('after_repo_name')::TEXT,
        sqlc.arg('after_pr_number')::INTEGER
    )
) DESC,
repo_owner, repo_name, pr_number
LIMIT sqlc.arg('max_rows');

-- name: ListGitHubPullRequestLinkerIDs :many
-- Everyone whose daemons ListLocalSyncedOpenGitHubPRsForOwner lists this PR for
-- while it is an open local PR.
SELECT DISTINCT linked_by_id::uuid AS linker_id FROM issue_pull_request
WHERE pull_request_id = $1 AND linked_by_id IS NOT NULL;

-- name: WorkspaceHasLocalGitHubPRSyncSource :one
-- Reports whether a workspace without a GitHub App or VCS integration has an
-- observed local gh PR sync source (at least one local-synced GitHub PR row,
-- installation_id = 0). Presence of a local runtime alone does not prove `gh`
-- is installed or authenticated on that host.
SELECT EXISTS (
    SELECT 1 FROM github_pull_request pr
    WHERE pr.workspace_id = $1 AND pr.installation_id = 0
)::boolean AS has_local_source;

-- name: ListMergedPullRequestHeads :many
-- Daemon GC lookup: the last commit of every pull request merged in the
-- workspace since the given time, newest first, across GitHub and the
-- self-hosted providers. GitLab webhooks carry no merge time, so the last
-- update stands in for it. The daemon deletes local work on this evidence, so a
-- GitHub row no App covers (installation_id = 0) counts only for the member who
-- reported this commit as merged. Pull requests linked only to issues in projects the caller
-- cannot see are left out; an unlinked one is outside any project. That check
-- is one indexed lookup per pull request: as EXISTS, the planner hashes the
-- links of every workspace.
SELECT head_sha FROM (
    SELECT gh.head_sha, COALESCE(gh.merged_at, gh.pr_updated_at) AS merged_at
    FROM github_pull_request gh
    WHERE gh.workspace_id = sqlc.arg('workspace_id') AND gh.state = 'merged' AND gh.head_sha <> ''
      AND (gh.installation_id > 0
           OR (gh.local_reporter_id = sqlc.narg('caller_id')::uuid AND gh.local_merged_head_sha = gh.head_sha))
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR COALESCE(
          (SELECT bool_or(i.id IS NOT NULL AND NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
           FROM issue_pull_request link LEFT JOIN issue i ON i.id = link.issue_id
           WHERE link.pull_request_id = gh.id),
          NOT ('00000000-0000-0000-0000-000000000000'::uuid = ANY(sqlc.narg('hidden_project_ids')::uuid[]))
      ))
    UNION ALL
    SELECT vcs.head_sha, COALESCE(vcs.merged_at, vcs.pr_updated_at) AS merged_at
    FROM vcs_pull_request vcs
    WHERE vcs.workspace_id = sqlc.arg('workspace_id') AND vcs.state = 'merged' AND vcs.head_sha <> ''
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR COALESCE(
          (SELECT bool_or(i.id IS NOT NULL AND NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
           FROM issue_vcs_pull_request link LEFT JOIN issue i ON i.id = link.issue_id
           WHERE link.pull_request_id = vcs.id),
          NOT ('00000000-0000-0000-0000-000000000000'::uuid = ANY(sqlc.narg('hidden_project_ids')::uuid[]))
      ))
) merged
WHERE merged.merged_at >= sqlc.arg('merged_since')::timestamptz
ORDER BY merged.merged_at DESC
LIMIT sqlc.arg('max_heads')::int;
