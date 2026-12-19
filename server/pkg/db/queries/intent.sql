-- Intents (feature flag intents_v1). An intent is an outcome the workspace is
-- working toward; issues hang under it through issue_intent. See migrations
-- 1059 to 1064.

-- name: ListIntents :many
SELECT * FROM intent
WHERE workspace_id = $1
ORDER BY position ASC, created_at ASC, id ASC;

-- name: GetIntent :one
SELECT * FROM intent
WHERE id = $1 AND workspace_id = $2;

-- name: CreateIntent :one
INSERT INTO intent (
    workspace_id, title, measure, status, owner_id, target_date,
    parent_intent_id, position, created_by_type, created_by_id
) VALUES (
    sqlc.arg('workspace_id'), sqlc.arg('title'), sqlc.arg('measure'), sqlc.arg('status'),
    sqlc.narg('owner_id'), sqlc.narg('target_date'), sqlc.narg('parent_intent_id'),
    COALESCE((SELECT MAX(position) + 1 FROM intent WHERE workspace_id = sqlc.arg('workspace_id')), 0),
    sqlc.arg('created_by_type'), sqlc.arg('created_by_id')
)
RETURNING *;

-- name: UpdateIntent :one
-- Nullable columns use an explicit set_* switch so a request can clear them
-- (null) as well as leave them alone (absent). status_changed_at moves only
-- when the status really changes.
UPDATE intent SET
    title = COALESCE(sqlc.narg('title'), title),
    measure = COALESCE(sqlc.narg('measure'), measure),
    status = COALESCE(sqlc.narg('status'), status),
    status_changed_at = CASE
        WHEN sqlc.narg('status')::text IS NOT NULL AND sqlc.narg('status')::text <> status THEN now()
        ELSE status_changed_at
    END,
    owner_id = CASE WHEN sqlc.arg('set_owner')::bool THEN sqlc.narg('owner_id')::uuid ELSE owner_id END,
    target_date = CASE WHEN sqlc.arg('set_target_date')::bool THEN sqlc.narg('target_date')::date ELSE target_date END,
    parent_intent_id = CASE WHEN sqlc.arg('set_parent')::bool THEN sqlc.narg('parent_intent_id')::uuid ELSE parent_intent_id END,
    position = COALESCE(sqlc.narg('position'), position),
    updated_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
RETURNING *;

-- name: DeleteIntent :one
DELETE FROM intent
WHERE id = $1 AND workspace_id = $2
RETURNING id;

-- The intent tables have no foreign keys (repo rule). Intent deletion clears
-- its dependents in the same application transaction.

-- name: DeleteIssueIntentsByIntent :exec
DELETE FROM issue_intent WHERE intent_id = $1 AND workspace_id = $2;

-- name: DeleteIntentEventsByIntent :exec
DELETE FROM intent_event WHERE intent_id = $1 AND workspace_id = $2;

-- name: ClearIntentParent :exec
UPDATE intent SET parent_intent_id = NULL, updated_at = now()
WHERE parent_intent_id = $1 AND workspace_id = $2;

-- name: ListIntentAncestorIDs :many
-- The chain of parents above an intent, nearest first, bounded so a damaged
-- row can never loop. Used to refuse a parent that would make a cycle.
WITH RECURSIVE up AS (
    SELECT i.id, i.parent_intent_id, 0 AS depth
    FROM intent i
    WHERE i.id = sqlc.arg('id') AND i.workspace_id = sqlc.arg('workspace_id')
    UNION ALL
    SELECT p.id, p.parent_intent_id, up.depth + 1
    FROM up
    JOIN intent p ON p.id = up.parent_intent_id AND p.workspace_id = sqlc.arg('workspace_id')
    WHERE up.depth < 64
)
SELECT up.id::uuid AS id FROM up ORDER BY depth;

-- name: InsertIntentEvent :exec
INSERT INTO intent_event (intent_id, workspace_id, kind, from_status, to_status, actor_type, actor_id)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: ListIntentEvents :many
SELECT * FROM intent_event
WHERE intent_id = $1 AND workspace_id = $2
ORDER BY created_at DESC, id DESC
LIMIT $3;

-- name: GetIssueIntentRow :one
SELECT * FROM issue_intent
WHERE issue_id = $1 AND workspace_id = $2;

-- name: UpsertIssueIntent :one
INSERT INTO issue_intent (issue_id, intent_id, workspace_id, set_by_type, set_by_id)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (issue_id) DO UPDATE SET
    intent_id = EXCLUDED.intent_id,
    set_by_type = EXCLUDED.set_by_type,
    set_by_id = EXCLUDED.set_by_id,
    created_at = now()
WHERE issue_intent.workspace_id = EXCLUDED.workspace_id
RETURNING *;

-- name: DeleteIssueIntent :exec
DELETE FROM issue_intent WHERE issue_id = $1 AND workspace_id = $2;

-- name: ResolveIssueIntent :one
-- The effective intent of one issue: its own row, else the nearest ancestor's.
WITH RECURSIVE chain AS (
    SELECT i.id AS cur_id, i.parent_issue_id AS next_id, 0 AS depth
    FROM issue i
    WHERE i.id = sqlc.arg('issue_id') AND i.workspace_id = sqlc.arg('workspace_id')
    UNION ALL
    SELECT p.id, p.parent_issue_id, chain.depth + 1
    FROM chain
    JOIN issue p ON p.id = chain.next_id AND p.workspace_id = sqlc.arg('workspace_id')
    WHERE chain.depth < 32
      AND NOT EXISTS (SELECT 1 FROM issue_intent x WHERE x.issue_id = chain.cur_id)
)
SELECT ii.intent_id, chain.cur_id::uuid AS source_issue_id, chain.depth::int AS depth
FROM chain
JOIN issue_intent ii ON ii.issue_id = chain.cur_id AND ii.workspace_id = sqlc.arg('workspace_id')
ORDER BY chain.depth
LIMIT 1;

-- name: ListWarTableIssues :many
-- Every issue the war table counts: open issues plus issues that reached a
-- done-category status in the last 7 days (built-in keys fall back to their
-- fixed category where a workspace has no catalog row), outside triage, minus private
-- projects the caller cannot see. Each row carries its effective intent
-- (own row, else nearest ancestor's), when it entered its current status and
-- the first characters of its latest comment, which is how a hand-back
-- ("Review needed", "Decision needed", "Human action needed") is recognized.
WITH RECURSIVE scope AS (
    SELECT i.id, i.parent_issue_id
    FROM issue i
    LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
    WHERE i.workspace_id = sqlc.arg('workspace_id')
      AND i.triage_state IS NULL
      AND COALESCE(s.category, CASE i.status
        WHEN 'backlog' THEN 'unstarted' WHEN 'todo' THEN 'unstarted'
        WHEN 'done' THEN 'done' WHEN 'cancelled' THEN 'closed' ELSE 'started' END) <> 'closed'
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (
          COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])
      ))
      AND (COALESCE(s.category, CASE i.status
        WHEN 'backlog' THEN 'unstarted' WHEN 'todo' THEN 'unstarted'
        WHEN 'done' THEN 'done' WHEN 'cancelled' THEN 'closed' ELSE 'started' END) <> 'done' OR i.updated_at >= now() - interval '7 days')
),
chain AS (
    SELECT sc.id AS issue_id, sc.id AS cur_id, sc.parent_issue_id AS next_id, 0 AS depth
    FROM scope sc
    UNION ALL
    SELECT chain.issue_id, p.id, p.parent_issue_id, chain.depth + 1
    FROM chain
    JOIN issue p ON p.id = chain.next_id AND p.workspace_id = sqlc.arg('workspace_id')
    WHERE chain.depth < 32
      AND NOT EXISTS (SELECT 1 FROM issue_intent x WHERE x.issue_id = chain.cur_id)
),
resolved AS (
    SELECT DISTINCT ON (chain.issue_id) chain.issue_id, ii.intent_id, (chain.depth = 0) AS explicit
    FROM chain
    JOIN issue_intent ii ON ii.issue_id = chain.cur_id AND ii.workspace_id = sqlc.arg('workspace_id')
    ORDER BY chain.issue_id, chain.depth
)
SELECT
    i.id,
    i.number,
    i.title,
    i.status,
    COALESCE(s.category, CASE i.status
        WHEN 'backlog' THEN 'unstarted' WHEN 'todo' THEN 'unstarted'
        WHEN 'done' THEN 'done' WHEN 'cancelled' THEN 'closed' ELSE 'started' END)::text AS status_category,
    i.priority,
    i.assignee_type,
    i.assignee_id,
    i.parent_issue_id,
    i.created_at,
    i.updated_at,
    r.intent_id::uuid AS intent_id,
    COALESCE(r.explicit, false)::bool AS explicit_intent,
    COALESCE((
        SELECT MAX(a.created_at) FROM activity_log a
        WHERE a.issue_id = i.id AND a.action = 'status_changed'
    ), i.created_at)::timestamptz AS status_since,
    COALESCE((
        SELECT LEFT(LTRIM(c.content, E' \t\r\n*_#>'), 40) FROM comment c
        WHERE c.issue_id = i.id AND c.type = 'comment' AND c.deleted_at IS NULL
        ORDER BY c.created_at DESC, c.id DESC
        LIMIT 1
    ), '')::text AS latest_comment_head
FROM scope sc
JOIN issue i ON i.id = sc.id
LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
LEFT JOIN resolved r ON r.issue_id = i.id
ORDER BY i.number;

-- name: ListWarTableActiveRuns :many
-- Runs queued or working on the workspace's issues right now, with the time
-- of their latest progress message.
SELECT
    t.id,
    t.agent_id,
    t.issue_id::uuid AS issue_id,
    t.status,
    t.started_at,
    t.created_at,
    (SELECT MAX(m.created_at) FROM task_message m WHERE m.task_id = t.id)::timestamptz AS last_message_at
FROM agent_task_queue t
JOIN issue i ON i.id = t.issue_id
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')
ORDER BY t.created_at;

-- name: ListWarTableMovements :many
-- Real movements on the workspace's issues since a cutoff: status changes to
-- in review or a done-category status, hand-back comments, and pull requests
-- linked or merged. Comments and other status changes are not movement.
SELECT * FROM (
    SELECT a.issue_id::uuid AS issue_id,
           (CASE WHEN a.details->>'to' = 'in_review' THEN 'in_review' ELSE 'done' END)::text AS kind,
           a.created_at AS at,
           a.actor_type::text AS actor_type,
           a.actor_id AS actor_id,
           (COALESCE(a.details->>'from', '') || ' -> ' || COALESCE(a.details->>'to', ''))::text AS summary,
           NULL::uuid AS comment_id
    FROM activity_log a
    LEFT JOIN issue_status s ON s.workspace_id = a.workspace_id AND s.key = a.details->>'to'
    WHERE a.workspace_id = sqlc.arg('workspace_id')
      AND a.action = 'status_changed'
      AND a.created_at >= sqlc.arg('since')::timestamptz
      AND (a.details->>'to' IN ('in_review', 'done') OR s.category = 'done')
    UNION ALL
    SELECT c.issue_id,
           'handback'::text,
           c.created_at,
           c.author_type::text,
           c.author_id,
           LEFT(LTRIM(c.content, E' \t\r\n*_#>'), 600)::text,
           c.id
    FROM comment c
    WHERE c.workspace_id = sqlc.arg('workspace_id')
      AND c.type = 'comment'
      AND c.deleted_at IS NULL
      AND c.created_at >= sqlc.arg('since')::timestamptz
      AND LTRIM(c.content, E' \t\r\n*_#>') ~* '^(review needed|decision needed|human action needed)'
    UNION ALL
    SELECT ipr.issue_id,
           (CASE WHEN pr.merged_at IS NOT NULL THEN 'pr_merged' ELSE 'pr_opened' END)::text,
           COALESCE(pr.merged_at, ipr.linked_at),
           ipr.linked_by_type::text,
           ipr.linked_by_id,
           (pr.repo_owner || '/' || pr.repo_name || '#' || pr.pr_number::text || ' ' || pr.title)::text,
           NULL::uuid
    FROM issue_pull_request ipr
    JOIN github_pull_request pr ON pr.id = ipr.pull_request_id
    WHERE pr.workspace_id = sqlc.arg('workspace_id')
      AND COALESCE(pr.merged_at, ipr.linked_at) >= sqlc.arg('since')::timestamptz
) m
ORDER BY m.at DESC
LIMIT 2000;

-- name: ListWarTableTokens :many
-- Tokens used by runs on the workspace's issues since a cutoff, per issue.
SELECT t.issue_id::uuid AS issue_id,
       SUM(u.input_tokens + u.output_tokens + u.cache_read_tokens + u.cache_write_tokens)::bigint AS tokens
FROM task_usage u
JOIN agent_task_queue t ON t.id = u.task_id
JOIN issue i ON i.id = t.issue_id
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND u.created_at >= sqlc.arg('since')::timestamptz
GROUP BY t.issue_id;
