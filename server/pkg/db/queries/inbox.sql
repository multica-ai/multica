-- name: ListInboxItems :many
-- The issue projections feed the inbox filters. Keep this column list
-- identical to ListArchivedInboxItems: the handler converts one row type into
-- the other.
SELECT i.*,
       iss.number AS issue_number,
       iss.status AS issue_status,
       iss.priority AS issue_priority,
       iss.project_id AS issue_project_id,
       iss.assignee_type AS issue_assignee_type,
       iss.assignee_id AS issue_assignee_id,
       iss.due_date AS issue_due_date,
       ARRAY(SELECT il.label_id::text FROM issue_to_label il
             WHERE iss.id IS NOT NULL AND il.issue_id = iss.id
             ORDER BY il.label_id)::text[] AS issue_label_ids,
       iss.title AS issue_title
FROM inbox_item i
LEFT JOIN issue iss ON iss.id = i.issue_id
WHERE i.workspace_id = $1 AND i.recipient_type = $2 AND i.recipient_id = $3 AND i.archived = false
  -- MUL-9333: a snoozed issue stays out of the inbox until its time. A row
  -- whose time has passed is listed again and keeps snoozed_until, which is
  -- how the client tells an issue that came back on its own.
  AND (i.snoozed_until IS NULL OR i.snoozed_until <= now())
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(iss.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
-- Newest first by when the row arrived or came back (returned_at), the order
-- idx_inbox_active_shown keeps. The
-- inbox keeps only its newest rows (inbox.ActiveLimit); inbox.Trimmer archives
-- the rest, and the limit bounds the response until it has.
ORDER BY GREATEST(i.created_at, i.returned_at) DESC, i.id DESC
LIMIT sqlc.arg('row_limit');

-- name: ListInboxIssueMentions :many
-- A full active list can omit older asks until the trimmer runs. Keep one
-- candidate per issue, using the whole live group's read state just as
-- Inbox does for finished issues. No comment bodies are needed.
SELECT DISTINCT ON (i.issue_id) i.id, i.issue_id, i.created_at, i.snoozed_until,
       i.settled_at, i.result_at, i.details, iss.status AS issue_status,
       NOT EXISTS (
           SELECT 1 FROM inbox_item n
           WHERE n.workspace_id = i.workspace_id AND n.issue_id = i.issue_id
             AND n.recipient_type = i.recipient_type AND n.recipient_id = i.recipient_id
             AND NOT n.archived AND NOT n.read
             AND (n.snoozed_until IS NULL OR n.snoozed_until <= now())
       ) AS group_read
FROM inbox_item i
JOIN issue iss ON iss.id = i.issue_id AND iss.workspace_id = i.workspace_id
WHERE i.workspace_id = $1 AND i.recipient_type = 'member' AND i.recipient_id = $2
  AND NOT i.archived AND (i.snoozed_until IS NULL OR i.snoozed_until <= now())
  AND i.type = 'mentioned' AND i.details->>'mention_via' = 'member'
  AND i.details->>'comment_id' <> '' AND i.details->>'squad_handoff' IS DISTINCT FROM 'true'
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(iss.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
ORDER BY i.issue_id, GREATEST(i.created_at, i.snoozed_until, i.result_at) DESC, i.id DESC;

-- name: ListArchivedInboxItems :many
-- Archived counterpart of ListInboxItems, backing the inbox's "Archived"
-- sub-view (MUL-3736).
--
-- An issue whose group still has an active row is excluded: archiving is
-- issue-level, so a NEW notification on an already-archived issue leaves the
-- old archived rows in place alongside the fresh active one. The issue belongs
-- in the main inbox at that point, and the two lists must stay mutually
-- exclusive per issue group — otherwise the same issue renders in both. The
-- exclusion lives here rather than in the client so neither list depends on
-- the other's cache being loaded. Items without an issue_id group on their own
-- id and can never have an active sibling, hence the IS NULL short-circuit.
--
-- LIMIT applies to ISSUE GROUPS, not raw notification rows. Applying it after
-- the final SELECT lets one noisy issue consume all 200 rows and hide other
-- archived issues, which makes both the visible list and its count too small.
-- The response stays bounded at two rows per group: the newest row the UI
-- renders plus, when different, the newest row carrying a comment anchor. The
-- client already merges those two rows while deduplicating, preserving direct
-- comment landing without sending every historical notification in the group.
-- Keep the materialized working set narrow: full row data is joined only for
-- the final selected ids, not copied for every archived notification scanned.
WITH active_issue AS MATERIALIZED (
    -- See ListArchivedInboxPage: read once, probed as a hash.
    SELECT DISTINCT active.issue_id
    FROM inbox_item active
    WHERE active.workspace_id = $1
      AND active.recipient_type = $2
      AND active.recipient_id = $3
      AND active.archived = false
      AND active.issue_id IS NOT NULL
), eligible_archived AS MATERIALIZED (
    SELECT i.id,
           COALESCE(i.issue_id, i.id) AS group_id,
           i.created_at,
           i.details
    FROM inbox_item i
    WHERE i.workspace_id = $1
      AND i.recipient_type = $2
      AND i.recipient_id = $3
      AND i.archived = true
      -- MUL-8472: private projects the caller cannot see.
      -- A row without an issue counts as outside any project, which a guest's
      -- hidden set holds (projectaccess.NoProject), as ListInboxItems does.
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(
          (SELECT hidden_issue.project_id FROM issue hidden_issue WHERE hidden_issue.id = i.issue_id),
          '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
      AND (i.issue_id IS NULL OR i.issue_id NOT IN (SELECT issue_id FROM active_issue))
), newest_groups AS (
    SELECT DISTINCT ON (group_id)
           group_id,
           id AS newest_id,
           created_at AS newest_created_at
    FROM eligible_archived
    ORDER BY group_id, created_at DESC, id DESC
), limited_groups AS (
    SELECT group_id, newest_id
    FROM newest_groups
    ORDER BY newest_created_at DESC, newest_id DESC
    LIMIT 200
), comment_anchors AS (
    SELECT DISTINCT ON (archived.group_id)
           archived.group_id,
           archived.id
    FROM eligible_archived archived
    JOIN limited_groups selected USING (group_id)
    WHERE NULLIF(archived.details->>'comment_id', '') IS NOT NULL
    ORDER BY archived.group_id, archived.created_at DESC, archived.id DESC
), selected_ids AS (
    SELECT newest_id AS id FROM limited_groups
    UNION
    SELECT id FROM comment_anchors
)
SELECT i.*,
       iss.number AS issue_number,
       iss.status AS issue_status,
       iss.priority AS issue_priority,
       iss.project_id AS issue_project_id,
       iss.assignee_type AS issue_assignee_type,
       iss.assignee_id AS issue_assignee_id,
       iss.due_date AS issue_due_date,
       ARRAY(SELECT il.label_id::text FROM issue_to_label il
             WHERE iss.id IS NOT NULL AND il.issue_id = iss.id
             ORDER BY il.label_id)::text[] AS issue_label_ids,
       iss.title AS issue_title
FROM inbox_item i
JOIN selected_ids selected ON selected.id = i.id
LEFT JOIN issue iss ON iss.id = i.issue_id
ORDER BY i.created_at DESC, i.id DESC;

-- name: GetInboxItemInWorkspace :one
SELECT * FROM inbox_item
WHERE id = $1 AND workspace_id = $2;

-- name: CreateInboxItem :one
-- A missing recipient is a quiet skip (pgx.ErrNoRows), not a delivery failure.
-- Check the insertion snapshot without adding recipient row locks.
--
-- MUL-9333: a row written on an issue the recipient has snoozed joins the
-- snooze, so it stays out of the inbox with the rest of the issue.
-- inbox.Deliver ends the snooze instead when the row is one that
-- wakes it. A joining row is the issue's newest, so it carries the issue's
-- return rank (returned_at, the snooze end); inbox.Deliver clears it from the
-- row that held it (HandInboxReturnToRow).
--
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO inbox_item (
    workspace_id, recipient_type, recipient_id,
    type, severity, issue_id, title, body,
    actor_type, actor_id, details, id,
    snoozed_until, snoozed_at, returned_at
)
SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, COALESCE(sqlc.narg('id')::uuid, gen_random_uuid()),
       snoozed.snoozed_until, snoozed.snoozed_at, snoozed.snoozed_until
FROM (SELECT 1) AS one
LEFT JOIN LATERAL (
    SELECT s.snoozed_until, s.snoozed_at
    FROM inbox_item s
    WHERE s.workspace_id = $1 AND s.recipient_type = $2 AND s.recipient_id = $3
      AND s.issue_id = $6 AND s.archived = false AND s.snoozed_until > now()
    ORDER BY s.snoozed_until DESC
    LIMIT 1
) AS snoozed ON true
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
-- A role this build does not know is no membership (see
-- GetMemberByUserAndWorkspace), so it is sent nothing.
AND (($2::text = 'member' AND EXISTS (
    SELECT 1 FROM member WHERE workspace_id = $1 AND user_id = $3
      AND role IN ('owner', 'admin', 'member', 'guest')
      -- Recheck guest access at delivery, including for workspace-visible projects.
      AND (role <> 'guest' OR $6::uuid IS NULL OR EXISTS (
          SELECT 1 FROM issue guest_issue
          JOIN project_member pm ON pm.workspace_id = guest_issue.workspace_id AND pm.project_id = guest_issue.project_id
          WHERE guest_issue.workspace_id = $1 AND guest_issue.id = $6 AND pm.user_id = $3
      ))
)) OR ($2::text = 'agent' AND EXISTS (
    SELECT 1 FROM agent WHERE workspace_id = $1 AND id = $3
)))
-- MUL-8472: a member outside a private project gets no notification about its
-- issues, whatever their workspace role. Only project members do.
AND NOT ($2::text = 'member' AND EXISTS (
    SELECT 1 FROM issue private_issue
    JOIN project private_project ON private_project.id = private_issue.project_id
    WHERE private_issue.id = $6
      AND private_project.visibility = 'private'
      AND NOT EXISTS (
          SELECT 1 FROM project_member pm
          WHERE pm.project_id = private_project.id AND pm.user_id = $3
      )
))
-- MUL-11573: the FOR KEY SHARE lock on the issue that the inbox_item.issue_id
-- foreign key used to take. A row for an issue that is being deleted waits for
-- the delete and then is not written, the same quiet skip as a missing
-- recipient.
AND ($6::uuid IS NULL OR EXISTS (SELECT 1 FROM issue WHERE issue.id = $6 FOR KEY SHARE))
RETURNING *;

-- name: MarkInboxRead :one
-- Opening a row in the inbox opens its issue, so it reads every active unread
-- row on that issue, not just the one shown (MUL-8618). The inbox renders one
-- row per issue carrying its newest item; reading only that item left older
-- unread siblings (an assignment under a later comment) unread for good, out of
-- sight. This is the same rule as MarkInboxReadByIssue, which reads an issue
-- opened outside the inbox. The item itself is read whether or not it is
-- archived; its siblings only while active, as in MarkInboxReadByIssue, which
-- keeps the probe on the partial index idx_inbox_active_by_issue. Items without
-- an issue are their own group. siblings_read is how many other rows it read.
WITH target AS (
    SELECT t.workspace_id, t.recipient_type, t.recipient_id, t.issue_id
    FROM inbox_item t
    WHERE t.id = $1 AND t.issue_id IS NOT NULL
), siblings AS (
    UPDATE inbox_item s SET read = true
    FROM target
    WHERE s.workspace_id = target.workspace_id
      AND s.recipient_type = target.recipient_type
      AND s.recipient_id = target.recipient_id
      AND s.issue_id = target.issue_id
      AND s.archived = false AND s.read = false
      AND s.id <> $1
    RETURNING s.id
)
UPDATE inbox_item AS item SET read = true
WHERE item.id = $1
RETURNING sqlc.embed(item), (SELECT count(*) FROM siblings)::bigint AS siblings_read;

-- name: MarkInboxUnread :one
-- Item-level, unlike MarkInboxRead: the inbox renders one row per issue
-- carrying that group's NEWEST item, and the group's read state is that item's
-- read state, so flipping the newest item is enough to make the row unread.
-- Flipping the whole group unread would resurrect older siblings the user
-- already dealt with and inflate CountUnreadInbox (which counts raw rows),
-- while changing nothing the UI shows.
UPDATE inbox_item SET read = false
WHERE id = $1
RETURNING *;

-- name: ArchiveInboxItem :one
-- Archiving ends a snooze (MUL-9333), on every archive path below: a row
-- restored later must not come back still hidden.
UPDATE inbox_item SET archived = true, snoozed_until = NULL, snoozed_at = NULL, returned_at = NULL
WHERE id = $1
RETURNING *;

-- name: DeleteInboxGroup :one
-- A visible inbox row groups notifications on an issue. Remove that group
-- only in the selected view, so older siblings cannot bring the row back and
-- deleting an active row does not erase its archived history.
--
-- The selected row goes by primary key and its siblings by recipient and
-- issue, one statement per view so each can use that view's partial index:
-- idx_inbox_active_by_issue or idx_inbox_archived_by_issue (MUL-11578).
-- Matching siblings on the selected row's archived flag, or on its id OR its
-- issue, can use neither index, and the planner then read every row the
-- recipient has in the view, which for the archive is unbounded. The EXISTS
-- gate skips the other view's statement, and both when the row has no issue.
--
-- The owner check on the selected row uses IS NOT DISTINCT FROM (the columns
-- are NOT NULL, so it means =) to keep it out of index conditions. The planner
-- estimates a recipient's rows at about one, the same as the primary key, and
-- on that tie it can pick idx_inbox_recipient_archived_created and read the
-- recipient's whole history to find one row.
WITH target AS (
    DELETE FROM inbox_item selected
    WHERE selected.id = $1
      AND selected.workspace_id IS NOT DISTINCT FROM $2
      AND selected.recipient_type IS NOT DISTINCT FROM 'member'
      AND selected.recipient_id IS NOT DISTINCT FROM $3
    RETURNING selected.issue_id, selected.archived
), active_siblings AS (
    DELETE FROM inbox_item sibling
    WHERE EXISTS (SELECT 1 FROM target WHERE target.issue_id IS NOT NULL AND NOT target.archived)
      AND sibling.workspace_id = $2 AND sibling.recipient_type = 'member' AND sibling.recipient_id = $3
      AND sibling.issue_id = (SELECT target.issue_id FROM target)
      AND sibling.archived = false AND sibling.id <> $1
    RETURNING sibling.id
), archived_siblings AS (
    DELETE FROM inbox_item sibling
    WHERE EXISTS (SELECT 1 FROM target WHERE target.issue_id IS NOT NULL AND target.archived)
      AND sibling.workspace_id = $2 AND sibling.recipient_type = 'member' AND sibling.recipient_id = $3
      AND sibling.issue_id = (SELECT target.issue_id FROM target)
      AND sibling.archived = true AND sibling.id <> $1
    RETURNING sibling.id
)
SELECT ((SELECT count(*) FROM target)
     + (SELECT count(*) FROM active_siblings)
     + (SELECT count(*) FROM archived_siblings))::bigint AS deleted;

-- name: ArchiveInboxByIssue :execrows
UPDATE inbox_item SET archived = true, snoozed_until = NULL, snoozed_at = NULL, returned_at = NULL
WHERE workspace_id = $1 AND recipient_type = $2 AND recipient_id = $3 AND issue_id = $4 AND archived = false;

-- name: ArchiveInboxByIssueKeepingQuestions :execrows
-- The actor auto-archive (acting on an issue clears your own notifications
-- for it) without the agent_question rows: acting on the issue, even
-- answering one question, does not answer another agent's question. Those
-- rows are archived when their own question is answered (MUL-7067). Likewise a
-- run that still waits for the actor's two-step verification keeps its row.
-- With arrived_before set, rows that arrived since are kept too: the action
-- could not have been about them. A handoff that became a result arrived when it
-- did (result_at).
UPDATE inbox_item SET archived = true, snoozed_until = NULL, snoozed_at = NULL, returned_at = NULL
WHERE workspace_id = $1 AND recipient_type = $2 AND recipient_id = $3 AND inbox_item.issue_id = $4 AND archived = false
  AND type <> 'agent_question'
  AND NOT (type = 'run_verification_required' AND EXISTS (
      SELECT 1 FROM agent_task_queue t
      WHERE t.issue_id = inbox_item.issue_id AND t.originator_user_id = inbox_item.recipient_id
        AND t.status = 'deferred' AND t.context->>'two_factor_hold' IS NOT NULL))
  AND (sqlc.narg('arrived_before')::timestamptz IS NULL OR GREATEST(created_at, result_at) < sqlc.narg('arrived_before')::timestamptz);

-- name: SettleInboxByIssue :execrows
-- A plain reply settles only direct comment mentions. When the recipient
-- put an agent to work on the issue at acted_at, what its active
-- rows asked of them by then is dealt with. An open question is only when
-- include_questions says so: then the recipient set it aside, and it can still
-- be answered. A run that still waits for their two-step verification is not
-- dealt with either. A row settled before is left alone unless a snooze brings it back
-- after that.
UPDATE inbox_item SET settled_at = sqlc.arg('acted_at')::timestamptz
WHERE workspace_id = $1 AND recipient_type = $2 AND recipient_id = $3 AND inbox_item.issue_id = $4 AND archived = false
  AND (NOT sqlc.arg('mentions_only')::bool OR
       (type = 'mentioned' AND details->>'mention_via' = 'member' AND details->>'comment_id' <> ''
        AND details->>'squad_handoff' IS DISTINCT FROM 'true'))
  AND (type <> 'agent_question' OR sqlc.arg('include_questions')::bool)
  AND NOT (type = 'run_verification_required' AND EXISTS (
      SELECT 1 FROM agent_task_queue t
      WHERE t.issue_id = inbox_item.issue_id AND t.originator_user_id = inbox_item.recipient_id
        AND t.status = 'deferred' AND t.context->>'two_factor_hold' IS NOT NULL))
  AND GREATEST(created_at, result_at) < sqlc.arg('acted_at')::timestamptz
  AND (settled_at IS NULL OR (settled_at < snoozed_until AND settled_at < sqlc.arg('acted_at')::timestamptz));

-- name: UnarchiveInboxByIssueTypeAndComment :many
-- Brings back one comment's rows of a type, e.g. an agent question's rows
-- when its answer is deleted and the question is open again.
UPDATE inbox_item SET archived = false, returned_at = now()
WHERE workspace_id = @workspace_id AND issue_id = @issue_id AND type = @type AND archived = true
  AND details->>'comment_id' = @comment_id::text
RETURNING id, recipient_type, recipient_id;

-- name: RestoreQuestionCardsClosedByAnswer :many
-- Brings back the cards of one agent question that were written already
-- archived because this answer had closed it (inbox.ClosedByAnswerDetail). A
-- card its recipient archived does not carry the answer and stays archived.
UPDATE inbox_item SET archived = false, returned_at = now()
WHERE workspace_id = @workspace_id AND issue_id = @issue_id AND type = 'agent_question' AND archived = true
  AND details->>'comment_id' = @comment_id::text
  AND details->>'closed_by_answer' = @answer_comment_id::text
RETURNING *;

-- name: UnarchiveInboxItem :one
-- Deliberately does not touch `read`: unarchiving restores an item to the main
-- inbox in the exact read/unread state it was archived in, so restoring an
-- unread item legitimately raises the unread badge again (MUL-3736).
-- returned_at ranks the row as just back for the inbox limit, so a restored
-- old notification is not trimmed straight back into the archive. Only the
-- restored row: its issue's older rows, restored by UnarchiveInboxByIssue,
-- keep their rank so a busy issue does not outrank the whole inbox.
--
-- Shares the closed agent_question guard with UnarchiveInboxByIssue: restoring
-- an answered, dismissed, or deleted question directly would falsely resurrect
-- "Waiting for your answer". Returns pgx.ErrNoRows when skipped so the caller
-- can still restore eligible sibling notifications on the issue.
UPDATE inbox_item i SET archived = false, returned_at = now()
WHERE i.id = $1
  AND NOT (
    i.type = 'agent_question'
    AND i.issue_id IS NOT NULL
    AND NULLIF(i.details->>'comment_id', '') IS NOT NULL
    AND EXISTS (
      SELECT 1 FROM comment c
      WHERE c.workspace_id = i.workspace_id
        AND c.issue_id = i.issue_id
        AND c.id::text = i.details->>'comment_id'
        AND (c.question_answered_at IS NOT NULL OR c.deleted_at IS NOT NULL)
    )
  )
RETURNING *;

-- name: UnarchiveInboxByIssue :execrows
-- Issue-level restore, mirroring ArchiveInboxByIssue: archiving one item
-- archives every sibling for the same issue, so unarchiving must bring the
-- whole group back, except agent_question rows whose question is already
-- closed (answered, dismissed, or deleted) — reviving those would falsely
-- show "Waiting for your answer" and pin the issue in Needs me.
-- Leaves `read` untouched for the same reason as above.
UPDATE inbox_item i SET archived = false
WHERE i.workspace_id = $1 AND i.recipient_type = $2 AND i.recipient_id = $3 AND i.issue_id = $4 AND i.archived = true
  AND NOT (
    i.type = 'agent_question'
    AND NULLIF(i.details->>'comment_id', '') IS NOT NULL
    AND EXISTS (
      SELECT 1 FROM comment c
      WHERE c.workspace_id = $1
        AND c.issue_id = $4
        AND c.id::text = i.details->>'comment_id'
        AND (c.question_answered_at IS NOT NULL OR c.deleted_at IS NOT NULL)
    )
  );

-- name: ArchiveInboxByIssueAndType :many
UPDATE inbox_item SET archived = true, snoozed_until = NULL, snoozed_at = NULL, returned_at = NULL
WHERE workspace_id = $1 AND issue_id = $2 AND type = $3 AND archived = false
RETURNING recipient_type, recipient_id;

-- name: FollowUpDismissedQuestion :many
-- Keep each existing reminder's rank and snooze. Only mark the dismisser's
-- reminder read. Leave previously archived or deleted reminders alone.
UPDATE inbox_item
SET type = 'question_follow_up', read = read OR recipient_id = @dismissed_by
WHERE workspace_id = @workspace_id AND issue_id = @issue_id
  AND recipient_type = 'member' AND type = 'agent_question' AND NOT archived
  AND details->>'comment_id' = @comment_id::text
RETURNING recipient_id;

-- name: ArchiveInboxByIssueTypeAndComment :many
-- Archives one comment's rows of a type, e.g. the agent_question rows of a
-- question once it is answered, leaving other questions on the issue open.
UPDATE inbox_item SET archived = true, snoozed_until = NULL, snoozed_at = NULL, returned_at = NULL
WHERE workspace_id = @workspace_id AND issue_id = @issue_id AND type = @type AND archived = false
  AND details->>'comment_id' = @comment_id::text
RETURNING recipient_type, recipient_id;

-- name: CountUnreadInbox :one
SELECT count(*) FROM inbox_item i
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND i.recipient_type = sqlc.arg('recipient_type')
  AND i.recipient_id = sqlc.arg('recipient_id')
  AND i.read = false
  AND i.archived = false
  AND (i.snoozed_until IS NULL OR i.snoozed_until <= now())
  -- MUL-8472: private projects the caller cannot see.
  -- A row without an issue counts as outside any project (see ListInboxItems).
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(
      (SELECT hidden_issue.project_id FROM issue hidden_issue WHERE hidden_issue.id = i.issue_id),
      '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])));

-- name: CountUnreadInboxByWorkspace :many
-- Per-workspace unread inbox counts for a recipient member, matching the
-- inbox UI's deduplicated view: notifications are grouped per issue
-- (Linear-style, one row per issue) and an issue counts as unread only when
-- its NEWEST non-archived item is unread. Opening an issue reads the whole
-- group now (MUL-8618), but rows read before that read only the newest item,
-- so counting raw unread rows would keep those older siblings alive and light
-- the switcher dot for a workspace whose inbox the user sees as empty
-- (MUL-3695). Items without an issue group on their own id. The
-- member join keeps counts scoped to workspaces the user still belongs to,
-- so a stale item left behind in a workspace the user has since left, or holds
-- a role this build does not know in, cannot light the dot.
--
-- The visibility checks run after the grouping, on each unread group's newest
-- row, so the issue and project lookups are paid per unread group instead of
-- per active row. That gives the same result only because visibility depends
-- on nothing but the issue, the recipient and the recipient's role in the
-- workspace, which are the same for every row of a group (member is unique per
-- workspace and user). A future check on a per-row column, such as the item's
-- type, has to filter inside the subquery, before DISTINCT ON picks a row.
SELECT newest.workspace_id, count(*) AS count
FROM (
    SELECT DISTINCT ON (i.workspace_id, COALESCE(i.issue_id, i.id))
        i.workspace_id, i.issue_id, i.recipient_id, i.read, m.role
    FROM inbox_item i
    JOIN member m ON m.workspace_id = i.workspace_id AND m.user_id = i.recipient_id
        AND m.role IN ('owner', 'admin', 'member', 'guest')
    WHERE i.recipient_type = 'member'
      AND i.recipient_id = $1
      AND i.archived = false
      -- MUL-9333: a snoozed issue does not count until it comes back.
      AND (i.snoozed_until IS NULL OR i.snoozed_until <= now())
    ORDER BY i.workspace_id, COALESCE(i.issue_id, i.id), i.created_at DESC
) newest
WHERE newest.read = false
  -- MUL-8472: issues in private projects the recipient is not a member of do
  -- not count.
  AND NOT EXISTS (
      SELECT 1 FROM issue private_issue
      JOIN project private_project ON private_project.id = private_issue.project_id
      WHERE private_issue.id = newest.issue_id
        AND private_project.visibility = 'private'
        AND NOT EXISTS (
            SELECT 1 FROM project_member pm
            WHERE pm.project_id = private_project.id AND pm.user_id = newest.recipient_id
        )
  )
  -- MUL-9420: a guest counts only issues in its own projects, so nothing
  -- outside a project and nothing in a project it is not a member of.
  AND (newest.role <> 'guest' OR EXISTS (
      SELECT 1 FROM issue guest_issue
      JOIN project_member gpm ON gpm.project_id = guest_issue.project_id AND gpm.user_id = newest.recipient_id
      WHERE guest_issue.id = newest.issue_id
  ))
GROUP BY newest.workspace_id;

-- name: MarkAllInboxRead :execrows
-- The batch actions act on what the inbox lists, so they skip snoozed issues
-- (MUL-9333).
UPDATE inbox_item SET read = true
WHERE workspace_id = $1 AND recipient_type = 'member' AND recipient_id = $2 AND archived = false AND read = false
  AND (snoozed_until IS NULL OR snoozed_until <= now());

-- name: MarkInboxReadByIssue :execrows
-- Reading an issue outside the inbox (its page, a side peek, the Unread view)
-- reads its notifications too, so the inbox does not ask about the same issue
-- again (MUL-8588). Every unread row in the issue's group, not just the newest,
-- whatever its severity: opening the issue shows all of it, so an assignment,
-- review request or mention on it counts as seen (MUL-8618; this replaces the
-- MUL-8596 rule that kept those unread). Opening the row in the inbox does the
-- same through MarkInboxRead. Archived rows are left as they are, as in
-- MarkAllInboxRead, which also keeps the lookup on the partial index
-- idx_inbox_active_by_issue.
-- A snoozed issue is left unread: viewing it elsewhere does not end the
-- snooze, and it comes back as something to look at (MUL-9333).
UPDATE inbox_item SET read = true
WHERE workspace_id = $1 AND recipient_type = 'member' AND recipient_id = $2
  AND issue_id = $3 AND archived = false AND read = false
  AND (snoozed_until IS NULL OR snoozed_until <= now());

-- name: ArchiveAllInbox :execrows
-- Every archive clears returned_at: a row restored later earns its rank anew
-- (UnarchiveInboxItem), so old return times never outrank the inbox again.
UPDATE inbox_item SET archived = true, returned_at = NULL
WHERE workspace_id = $1 AND recipient_type = 'member' AND recipient_id = $2 AND archived = false
  AND (snoozed_until IS NULL OR snoozed_until <= now());

-- name: ArchiveAllReadInbox :execrows
-- "Read" is the state of the one issue row the inbox renders: the newest
-- active notification in that issue group. Archive every row in groups whose
-- newest row is read, and leave an unread group wholly untouched. Updating raw
-- read rows instead makes an older unread sibling reappear after the newest
-- row is archived (and can archive an older read sibling under an unread row).
WITH newest_groups AS (
    SELECT DISTINCT ON (COALESCE(i.issue_id, i.id))
           COALESCE(i.issue_id, i.id) AS group_id,
           i.read
    FROM inbox_item i
    WHERE i.workspace_id = $1
      AND i.recipient_type = 'member'
      AND i.recipient_id = $2
      AND i.archived = false
      AND (i.snoozed_until IS NULL OR i.snoozed_until <= now())
    ORDER BY COALESCE(i.issue_id, i.id), i.created_at DESC, i.id DESC
), read_groups AS (
    SELECT group_id
    FROM newest_groups
    WHERE read = true
)
UPDATE inbox_item i SET archived = true, returned_at = NULL
FROM read_groups selected
WHERE i.workspace_id = $1
  AND i.recipient_type = 'member'
  AND i.recipient_id = $2
  AND i.archived = false
  AND COALESCE(i.issue_id, i.id) = selected.group_id;

-- name: ArchiveCompletedInbox :execrows
-- Snoozed issues included: a done issue leaves the inbox either way.
UPDATE inbox_item i SET archived = true, snoozed_until = NULL, snoozed_at = NULL, returned_at = NULL
WHERE i.workspace_id = $1 AND i.recipient_type = 'member' AND i.recipient_id = $2 AND i.archived = false
  AND i.issue_id IN (
    SELECT id FROM issue
    WHERE workspace_id = $1
      AND status = ANY(sqlc.arg('terminal_status_keys')::text[])
  );

-- name: SnoozeInboxGroup :many
-- Snooze is issue-level, like archive (MUL-9333): every active row the
-- recipient has on the item's issue carries the time it comes back. Changing
-- the time of a running snooze keeps when it started, so the count of what
-- arrived meanwhile carries on. The newest row turns unread, so the issue
-- comes back as something to look at.
WITH target AS (
    SELECT t.workspace_id, t.recipient_type, t.recipient_id, t.issue_id
    FROM inbox_item t
    WHERE t.id = sqlc.arg('id') AND t.issue_id IS NOT NULL AND t.archived = false
), newest AS (
    SELECT n.id
    FROM inbox_item n
    JOIN target ON n.workspace_id = target.workspace_id
        AND n.recipient_type = target.recipient_type
        AND n.recipient_id = target.recipient_id
        AND n.issue_id = target.issue_id
    WHERE n.archived = false
    ORDER BY n.created_at DESC, n.id DESC
    LIMIT 1
)
UPDATE inbox_item item
SET snoozed_until = sqlc.arg('snoozed_until')::timestamptz,
    snoozed_at = CASE WHEN item.snoozed_until > now() AND item.snoozed_at IS NOT NULL THEN item.snoozed_at ELSE now() END,
    read = CASE WHEN item.id = (SELECT id FROM newest) THEN false ELSE item.read END,
    -- The issue comes back on top when the snooze ends: the newest row ranks
    -- by that time for the inbox limit, the others by when they arrived.
    returned_at = CASE WHEN item.id = (SELECT id FROM newest) THEN sqlc.arg('snoozed_until')::timestamptz END
FROM target
WHERE item.workspace_id = target.workspace_id
  AND item.recipient_type = target.recipient_type
  AND item.recipient_id = target.recipient_id
  AND item.issue_id = target.issue_id
  AND item.archived = false
RETURNING item.*;

-- name: SnoozeInboxByIssue :many
-- Issue-level snooze when starting from an issue rather than an inbox row
-- (MUL-11141). Mirrors SnoozeInboxGroup for every active row the recipient
-- already has on the issue; returns 0 rows when the issue has none, so the
-- caller can create a standalone reminder row instead.
WITH newest AS (
    SELECT n.id
    FROM inbox_item n
    WHERE n.workspace_id = sqlc.arg('workspace_id')
      AND n.recipient_type = sqlc.arg('recipient_type')
      AND n.recipient_id = sqlc.arg('recipient_id')
      AND n.issue_id = sqlc.arg('issue_id')
      AND n.archived = false
    ORDER BY n.created_at DESC, n.id DESC
    LIMIT 1
)
UPDATE inbox_item item
SET snoozed_until = sqlc.arg('snoozed_until')::timestamptz,
    snoozed_at = CASE WHEN item.snoozed_until > now() AND item.snoozed_at IS NOT NULL THEN item.snoozed_at ELSE now() END,
    read = CASE WHEN item.id = (SELECT id FROM newest) THEN false ELSE item.read END,
    returned_at = CASE WHEN item.id = (SELECT id FROM newest) THEN sqlc.arg('snoozed_until')::timestamptz END
WHERE item.workspace_id = sqlc.arg('workspace_id')
  AND item.recipient_type = sqlc.arg('recipient_type')
  AND item.recipient_id = sqlc.arg('recipient_id')
  AND item.issue_id = sqlc.arg('issue_id')
  AND item.archived = false
RETURNING item.*;

-- name: CreateSnoozedInboxItem :one
-- Inserts a standalone personal snooze reminder for an issue that currently has
-- no active inbox rows for the caller (MUL-11141). Guarded by NOT EXISTS so
-- concurrent snooze requests cannot insert duplicates; a caller receiving
-- pgx.ErrNoRows retries SnoozeInboxByIssue. created_at = snoozed_at = now()
-- keeps the initial updates-while-snoozed count at 0.
--
-- Takes the workspace write fence (see LockWorkspaceForDelete).
INSERT INTO inbox_item (
    workspace_id, recipient_type, recipient_id,
    type, severity, issue_id, title,
    actor_type, read, archived,
    created_at, snoozed_until, snoozed_at, returned_at
)
SELECT sqlc.arg('workspace_id'), 'member', sqlc.arg('recipient_id'),
       'issue_snoozed', 'info', sqlc.arg('issue_id'), sqlc.arg('title'),
       'system', false, false,
       now(), sqlc.arg('snoozed_until')::timestamptz, now(), sqlc.arg('snoozed_until')::timestamptz
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = sqlc.arg('workspace_id') FOR KEY SHARE)
AND NOT EXISTS (
    SELECT 1 FROM inbox_item active
    WHERE active.workspace_id = sqlc.arg('workspace_id')
      AND active.recipient_type = 'member'
      AND active.recipient_id = sqlc.arg('recipient_id')
      AND active.issue_id = sqlc.arg('issue_id')
      AND active.archived = false
)
  -- The FOR KEY SHARE lock the inbox_item.issue_id foreign key used to take
  -- (MUL-11573); see CreateInboxItem.
  AND EXISTS (SELECT 1 FROM issue WHERE issue.id = sqlc.arg('issue_id') FOR KEY SHARE)
RETURNING *;

-- name: LockInboxIssueSnooze :exec
-- Serializes snooze/unsnooze mutations per (workspace, recipient, issue) inside
-- a transaction so concurrent snooze requests cannot create duplicate
-- standalone reminder rows (MUL-11141).
SELECT pg_advisory_xact_lock(
    hashtextextended(
        sqlc.arg('workspace_id')::text || ':' || sqlc.arg('recipient_id')::text || ':' || sqlc.arg('issue_id')::text,
        0
    )
);

-- name: DeleteSnoozedReminderByIssue :execrows
-- Removes active standalone snooze reminder row(s) that are STILL snoozed
-- (snoozed_until > now()). Once a reminder has returned to the inbox — either
-- by expiring or via explicit unsnooze — discard leaves it alone so a stale
-- Undo cannot delete an active inbox row (MUL-11141).
DELETE FROM inbox_item
WHERE workspace_id = $1
  AND recipient_type = $2
  AND recipient_id = $3
  AND issue_id = $4
  AND archived = false
  AND type = 'issue_snoozed'
  AND snoozed_until > now();

-- name: UnsnoozeActiveSnoozedGroup :many
-- Ends an active (not yet expired) snooze on one issue. Used by discard so
-- real notifications that joined a snooze return to the inbox while already
-- expired snoozes are left untouched (MUL-11141).
WITH newest AS (
    SELECT n.id FROM inbox_item n
    WHERE n.workspace_id = $1 AND n.recipient_type = $2 AND n.recipient_id = $3 AND n.issue_id = $4
      AND n.archived = false
    ORDER BY n.created_at DESC, n.id DESC
    LIMIT 1
)
UPDATE inbox_item AS item SET snoozed_until = NULL, snoozed_at = NULL,
    returned_at = CASE WHEN item.id = (SELECT id FROM newest) THEN now() END
WHERE item.workspace_id = $1 AND item.recipient_type = $2 AND item.recipient_id = $3 AND item.issue_id = $4
  AND item.archived = false AND item.snoozed_until > now()
RETURNING item.*;

-- name: GetNewestPreSnoozeInboxRowID :one
-- Returns the newest active row on an issue that already existed when the
-- snooze began (created_at <= snoozed_at), so undoing a snooze with read=true
-- restores only that row and leaves notifications that arrived during the
-- snooze unread (MUL-11141).
SELECT id FROM inbox_item
WHERE workspace_id = $1
  AND recipient_type = $2
  AND recipient_id = $3
  AND issue_id = $4
  AND archived = false
  AND snoozed_until IS NOT NULL
  AND (snoozed_at IS NULL OR created_at <= snoozed_at)
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- name: MarkSingleInboxRowRead :exec
-- Marks only one specific active inbox row read without touching siblings on
-- the same issue, preserving unread state on notifications that arrived during
-- a snooze (MUL-11141).
UPDATE inbox_item SET read = true
WHERE id = $1
  AND workspace_id = $2
  AND recipient_type = $3
  AND recipient_id = $4
  AND issue_id = $5
  AND archived = false;

-- name: UnsnoozeInboxGroup :many
-- Ends a snooze on one issue: back in the inbox now. Also clears the time a
-- snooze that already ran out left on the rows. The issue's newest row ranks
-- as back now for the inbox limit, or when the snooze ran out if it already
-- had; the others rank by when they arrived.
WITH newest AS (
    SELECT n.id FROM inbox_item n
    WHERE n.workspace_id = $1 AND n.recipient_type = $2 AND n.recipient_id = $3 AND n.issue_id = $4
      AND n.archived = false
    ORDER BY n.created_at DESC, n.id DESC
    LIMIT 1
)
UPDATE inbox_item AS item SET snoozed_until = NULL, snoozed_at = NULL,
    returned_at = CASE WHEN item.id = (SELECT id FROM newest) THEN LEAST(item.snoozed_until, now()) END
WHERE item.workspace_id = $1 AND item.recipient_type = $2 AND item.recipient_id = $3 AND item.issue_id = $4
  AND item.archived = false AND item.snoozed_until IS NOT NULL
RETURNING item.*;

-- name: ListSnoozedInbox :many
-- The recipient's snoozed issues, soonest back first (MUL-9333). `updates` is
-- how many rows arrived while snoozed; `item_id` is the issue's newest row,
-- the one the snooze endpoints take. `issue_number` builds the identifier the
-- row links to; `issue_title` and `issue_status` let the row render without
-- fetching each issue (MUL-10056).
SELECT g.issue_id::uuid AS issue_id,
       newest.id AS item_id,
       g.snoozed_until::timestamptz AS snoozed_until,
       g.snoozed_at::timestamptz AS snoozed_at,
       g.updates::bigint AS updates,
       g.standalone::boolean AS standalone,
       iss.number AS issue_number,
       iss.title AS issue_title,
       iss.status AS issue_status
FROM (
    SELECT i.issue_id,
           max(i.snoozed_until) AS snoozed_until,
           min(i.snoozed_at) AS snoozed_at,
           count(*) FILTER (WHERE i.snoozed_at IS NOT NULL AND i.created_at > i.snoozed_at) AS updates,
           bool_and(i.type = 'issue_snoozed') AS standalone
    FROM inbox_item i
    WHERE i.workspace_id = sqlc.arg('workspace_id')
      AND i.recipient_type = 'member'
      AND i.recipient_id = sqlc.arg('recipient_id')
      AND i.archived = false
      AND i.issue_id IS NOT NULL
      AND i.snoozed_until > now()
      -- MUL-8472: private projects the caller cannot see.
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT EXISTS (
          SELECT 1 FROM issue hidden_issue
          WHERE hidden_issue.id = i.issue_id
            AND COALESCE(hidden_issue.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])
      ))
    GROUP BY i.issue_id
) g
JOIN LATERAL (
    SELECT n.id
    FROM inbox_item n
    WHERE n.workspace_id = sqlc.arg('workspace_id')
      AND n.recipient_type = 'member'
      AND n.recipient_id = sqlc.arg('recipient_id')
      AND n.issue_id = g.issue_id
      AND n.archived = false
    ORDER BY n.created_at DESC, n.id DESC
    LIMIT 1
) newest ON true
LEFT JOIN issue iss ON iss.id = g.issue_id
ORDER BY g.snoozed_until ASC, g.issue_id;

-- name: InboxOverflows :one
-- Whether the recipient's inbox shows more than `keep` rows, by the rules
-- ListInboxItems shows them: active, not snoozed, outside the projects the
-- recipient cannot see (hidden_project_ids), ranked by when they arrived or
-- came back.
SELECT count(*) > 0 FROM (
    SELECT 1 FROM inbox_item i
    LEFT JOIN issue iss ON iss.id = i.issue_id
    WHERE i.workspace_id = $1 AND i.recipient_type = $2 AND i.recipient_id = $3
      AND i.archived = false
      AND (i.snoozed_until IS NULL OR i.snoozed_until <= now())
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL
           OR NOT (COALESCE(iss.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
    ORDER BY GREATEST(i.created_at, i.returned_at) DESC, i.id DESC
    OFFSET sqlc.arg('keep')::int
    LIMIT 1
) beyond;

-- name: ArchiveInboxOverflow :execrows
-- Archives up to batch_size of the recipient's shown rows ranked below the
-- newest `keep`, oldest first, in ListInboxItems' order. The boundary is read
-- in the same statement, so every batch sees the inbox as it is now. Rows are
-- archived one by one: unlike the issue-level archive actions, newer rows on
-- the same issue stay. Snoozed rows, and rows in projects the recipient can
-- no longer see, neither count nor get archived: a snooze is never ended
-- behind the user's back, and hidden rows never push out visible ones. SKIP LOCKED keeps a trim from waiting on, or
-- deadlocking with, the user's own inbox writes; InboxOverflows tells the
-- caller whether skipped rows remain.
-- MATERIALIZED: the boundary is read once per statement, not once per row.
WITH boundary AS MATERIALIZED (
    SELECT GREATEST(b.created_at, b.returned_at) AS shown_at, b.id
    FROM inbox_item b
    LEFT JOIN issue b_iss ON b_iss.id = b.issue_id
    WHERE b.workspace_id = sqlc.arg('workspace_id') AND b.recipient_type = sqlc.arg('recipient_type')
      AND b.recipient_id = sqlc.arg('recipient_id')
      AND b.archived = false
      AND (b.snoozed_until IS NULL OR b.snoozed_until <= now())
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL
           OR NOT (COALESCE(b_iss.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
    ORDER BY GREATEST(b.created_at, b.returned_at) DESC, b.id DESC
    OFFSET sqlc.arg('keep')::int - 1
    LIMIT 1
), overflow AS (
    SELECT o.id FROM inbox_item o
    CROSS JOIN boundary
    LEFT JOIN issue o_iss ON o_iss.id = o.issue_id
    WHERE o.workspace_id = sqlc.arg('workspace_id') AND o.recipient_type = sqlc.arg('recipient_type')
      AND o.recipient_id = sqlc.arg('recipient_id')
      AND o.archived = false
      AND (o.snoozed_until IS NULL OR o.snoozed_until <= now())
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL
           OR NOT (COALESCE(o_iss.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
      AND (GREATEST(o.created_at, o.returned_at), o.id) < (boundary.shown_at, boundary.id)
      -- An issue back from a snooze whose newest row does not carry the
      -- return yet (written by an older server, or not normalized) ranks too
      -- low here; never archive that row on its stale rank.
      AND NOT (o.issue_id IS NOT NULL AND o.snoozed_until IS NOT NULL
               AND (o.returned_at IS NULL OR o.returned_at < o.snoozed_until)
               AND NOT EXISTS (
                   SELECT 1 FROM inbox_item newer
                   WHERE newer.workspace_id = o.workspace_id AND newer.recipient_type = o.recipient_type
                     AND newer.recipient_id = o.recipient_id AND newer.issue_id = o.issue_id
                     AND newer.archived = false
                     AND (newer.created_at, newer.id) > (o.created_at, o.id)
               ))
    ORDER BY GREATEST(o.created_at, o.returned_at), o.id
    LIMIT sqlc.arg('batch_size')::int
    FOR UPDATE OF o SKIP LOCKED
)
-- ANY(ARRAY(...)) keeps the update on primary-key lookups; a join against the
-- CTE lets the planner pick a scan of the whole table.
UPDATE inbox_item AS item SET archived = true, snoozed_until = NULL, snoozed_at = NULL, returned_at = NULL
WHERE item.id = ANY (ARRAY(SELECT overflow.id FROM overflow));

-- name: NormalizeInboxReturns :execrows
-- Leaves at most one row per issue ranked by its return (returned_at): the
-- issue's newest active row, carrying the latest return any of its rows had,
-- or its snooze time. Writes keep this true; this repairs what they could not,
-- such as rows an older server wrote during a rollout. Fixes up to batch_size
-- rows, skipping rows another write holds, so it never waits on a lock; the
-- caller runs it again while it returns a full batch.
-- MATERIALIZED: each step runs once; inlined, a planner without statistics
-- re-ran them for every row.
WITH marked AS MATERIALIZED (
    SELECT g.issue_id, max(g.returned_at) AS returned_at
    FROM inbox_item g
    WHERE g.workspace_id = sqlc.arg('workspace_id') AND g.recipient_type = sqlc.arg('recipient_type')
      AND g.recipient_id = sqlc.arg('recipient_id')
      AND g.archived = false AND g.issue_id IS NOT NULL
      AND (g.returned_at IS NOT NULL OR g.snoozed_until IS NOT NULL)
    GROUP BY g.issue_id
), wanted AS MATERIALIZED (
    SELECT DISTINCT ON (r.issue_id) r.issue_id, r.id,
           GREATEST(marked.returned_at, r.snoozed_until) AS returned_at
    FROM inbox_item r
    JOIN marked ON marked.issue_id = r.issue_id
    WHERE r.workspace_id = sqlc.arg('workspace_id') AND r.recipient_type = sqlc.arg('recipient_type')
      AND r.recipient_id = sqlc.arg('recipient_id')
      AND r.archived = false
    ORDER BY r.issue_id, r.created_at DESC, r.id DESC
), stale AS (
    SELECT item.id, CASE WHEN item.id = wanted.id THEN wanted.returned_at END AS returned_at
    FROM inbox_item item
    JOIN wanted ON wanted.issue_id = item.issue_id
    WHERE item.workspace_id = sqlc.arg('workspace_id') AND item.recipient_type = sqlc.arg('recipient_type')
      AND item.recipient_id = sqlc.arg('recipient_id')
      AND item.archived = false
      AND item.returned_at IS DISTINCT FROM (CASE WHEN item.id = wanted.id THEN wanted.returned_at END)
    ORDER BY item.issue_id, item.id
    LIMIT sqlc.arg('batch_size')::int
    FOR UPDATE OF item SKIP LOCKED
)
UPDATE inbox_item AS fixed
SET returned_at = (SELECT stale.returned_at FROM stale WHERE stale.id = fixed.id)
WHERE fixed.id = ANY (ARRAY(SELECT stale.id FROM stale));

-- name: HandInboxReturnToRow :exec
-- Clears the issue's return rank from the active rows older than keep_id, the
-- row that now carries it (see CreateInboxItem). Only older rows: two joining
-- rows handing over concurrently, in either order, leave the rank on the newer.
UPDATE inbox_item AS item SET returned_at = NULL
FROM inbox_item AS kept
WHERE kept.id = sqlc.arg('keep_id')
  AND item.workspace_id = $1 AND item.recipient_type = $2 AND item.recipient_id = $3 AND item.issue_id = $4
  AND item.archived = false AND item.returned_at IS NOT NULL
  AND (item.created_at, item.id) < (kept.created_at, kept.id);

-- name: InboxReturnsSettled :one
-- Whether NormalizeInboxReturns has nothing left to fix for the recipient,
-- rows another write holds included. The inbox limit archives only then, so
-- an unsettled duplicate rank never widens the set of rows it keeps.
WITH marked AS MATERIALIZED (
    SELECT g.issue_id, max(g.returned_at) AS returned_at
    FROM inbox_item g
    WHERE g.workspace_id = $1 AND g.recipient_type = $2 AND g.recipient_id = $3
      AND g.archived = false AND g.issue_id IS NOT NULL
      AND (g.returned_at IS NOT NULL OR g.snoozed_until IS NOT NULL)
    GROUP BY g.issue_id
), wanted AS MATERIALIZED (
    SELECT DISTINCT ON (r.issue_id) r.issue_id, r.id,
           GREATEST(marked.returned_at, r.snoozed_until) AS returned_at
    FROM inbox_item r
    JOIN marked ON marked.issue_id = r.issue_id
    WHERE r.workspace_id = $1 AND r.recipient_type = $2 AND r.recipient_id = $3
      AND r.archived = false
    ORDER BY r.issue_id, r.created_at DESC, r.id DESC
)
SELECT count(*) = 0 FROM (
    SELECT 1 FROM inbox_item item
    JOIN wanted ON wanted.issue_id = item.issue_id
    WHERE item.workspace_id = $1 AND item.recipient_type = $2 AND item.recipient_id = $3
      AND item.archived = false
      AND item.returned_at IS DISTINCT FROM (CASE WHEN item.id = wanted.id THEN wanted.returned_at END)
    LIMIT 1
) unsettled;

-- name: BackfillInboxSnoozeReturns :execrows
-- Gives up to batch_size snoozed issues their return rank where a writer that
-- predates returned_at left it out: the issue's newest active row ranks by
-- when the snooze ends. Snoozes set before the column existed, and by an
-- older server during the rollout. Skips rows another write holds and
-- touches only rows still without a rank, so it can run again at any time.
-- workspace_id narrows it for tests; production passes NULL.
WITH candidates AS (
    SELECT s.id
    FROM inbox_item s
    WHERE (sqlc.narg('workspace_id')::uuid IS NULL OR s.workspace_id = sqlc.narg('workspace_id')::uuid)
      AND s.archived = false AND s.issue_id IS NOT NULL
      AND s.snoozed_until IS NOT NULL AND s.returned_at IS NULL
      AND NOT EXISTS (
          SELECT 1 FROM inbox_item newer
          WHERE newer.workspace_id = s.workspace_id AND newer.recipient_type = s.recipient_type
            AND newer.recipient_id = s.recipient_id AND newer.issue_id = s.issue_id
            AND newer.archived = false
            AND (newer.created_at, newer.id) > (s.created_at, s.id)
      )
    LIMIT sqlc.arg('batch_size')::int
    FOR UPDATE OF s SKIP LOCKED
)
UPDATE inbox_item AS item SET returned_at = item.snoozed_until
WHERE item.id = ANY (ARRAY(SELECT candidates.id FROM candidates));
