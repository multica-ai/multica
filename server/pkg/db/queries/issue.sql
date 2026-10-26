-- name: ListIssues :many
-- involves_user_id widens the assignee filter to surface issues where the user
-- is *indirectly* the assignee — via an owned agent or a squad led by an owned
-- agent. The semantics intentionally exclude direct member assignment
-- (`assignee_type='member' AND assignee_id=involves_user_id`) because that is
-- already the meaning of the `assignee_id` filter (tab 1 "Assigned to me"),
-- and the two filters must produce disjoint result sets.
SELECT i.id, i.workspace_id, i.title, i.description, i.status, i.priority,
       i.assignee_type, i.assignee_id, i.creator_type, i.creator_id, i.requester_user_id,
       i.parent_issue_id, i.position, i.start_date, i.due_date, i.created_at, i.updated_at, i.last_activity_at, i.number, i.project_id, i.metadata, i.stage, i.properties,
       i.revision, i.duplicate_of_issue_id
FROM issue i
WHERE i.workspace_id = $1
  AND (sqlc.narg('status')::text IS NULL OR i.status = sqlc.narg('status'))
  AND (sqlc.narg('priority')::text IS NULL OR i.priority = sqlc.narg('priority'))
  AND (sqlc.narg('assignee_id')::uuid IS NULL OR i.assignee_id = sqlc.narg('assignee_id'))
  AND (sqlc.narg('assignee_ids')::uuid[] IS NULL OR i.assignee_id = ANY(sqlc.narg('assignee_ids')::uuid[]))
  AND (sqlc.narg('creator_id')::uuid IS NULL OR i.creator_id = sqlc.narg('creator_id'))
  AND (sqlc.narg('created_by_user_id')::uuid IS NULL OR (i.creator_type = 'member' AND i.creator_id = sqlc.narg('created_by_user_id')) OR i.requester_user_id = sqlc.narg('created_by_user_id'))
  AND (sqlc.narg('project_id')::uuid IS NULL OR i.project_id = sqlc.narg('project_id'))
  -- MUL-8472: private projects the caller cannot see.
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
  AND (sqlc.narg('scheduled')::bool IS NULL OR (i.start_date IS NOT NULL OR i.due_date IS NOT NULL))
  AND (sqlc.narg('metadata_filter')::jsonb IS NULL OR i.metadata @> sqlc.narg('metadata_filter')::jsonb)
  AND (
    sqlc.narg('involves_user_id')::uuid IS NULL
    -- (1) assignee is an agent owned by the user
    OR (i.assignee_type = 'agent' AND i.assignee_id IN (
          SELECT a.id FROM agent a
           WHERE a.workspace_id = $1
             AND a.owner_id     = sqlc.narg('involves_user_id')::uuid
    ))
    -- (2) assignee is a squad whose canonical leader is an agent owned by the
    -- user. We read squad.leader_id directly rather than relying on a
    -- squad_member row, because the leader copy in squad_member is best-effort
    -- (see squad.go AddSquadMember error handling).
    OR (i.assignee_type = 'squad' AND i.assignee_id IN (
          SELECT s.id
            FROM squad s
            JOIN agent a ON a.id = s.leader_id
           WHERE s.workspace_id = $1
             AND a.workspace_id = $1
             AND a.owner_id     = sqlc.narg('involves_user_id')::uuid
    ))
  )
ORDER BY i.position ASC, i.created_at DESC
LIMIT $2 OFFSET $3;

-- name: GetIssue :one
SELECT * FROM issue
WHERE id = $1;

-- name: CountIssuesInTriage :one
-- How many of these issues are in Triage. The batch parent-write guard only
-- needs "any", and a count keeps the check one round trip regardless of size.
SELECT count(*) FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')
  AND id = ANY(sqlc.arg('issue_ids')::uuid[])
  AND triage_state IS NOT NULL;

-- name: GetIssueGCStatus :one
SELECT workspace_id, status, updated_at
FROM issue
WHERE id = $1;

-- name: ListIssueGCStatuses :many
SELECT id, status, updated_at
FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')
  AND id = ANY(sqlc.arg('issue_ids')::uuid[]);

-- name: GetIssueInWorkspace :one
SELECT * FROM issue
WHERE id = $1 AND workspace_id = $2;

-- name: GetIssueInWorkspaceWithoutDescription :one
-- GetIssueInWorkspace with the (up to 64k-char) description column replaced
-- by NULL. Used by detail reads that project description out, so the large
-- column is never read from storage.
SELECT id, workspace_id, title, NULL::text AS description, status, priority,
       assignee_type, assignee_id, creator_type, creator_id, parent_issue_id,
       acceptance_criteria, context_refs, position, due_date, created_at,
       updated_at, number, project_id, origin_type, origin_id, first_executed_at,
       start_date, metadata, stage, properties, revision, last_activity_at,
       triage_state, duplicate_of_issue_id, requester_user_id, description_revision
FROM issue
WHERE id = $1 AND workspace_id = $2;

-- name: GetIssueMetadataInWorkspace :one
-- Reloads the committed metadata snapshot after a conditional mutation
-- returns no rows, without fetching the rest of the issue payload.
SELECT metadata, revision FROM issue
WHERE id = $1 AND workspace_id = $2;

-- name: LockIssueForChannelMediaBind :one
-- Channel media resolves after /issue creation. Hold a key-share lock while
-- the attachment row is written so a concurrent issue delete cannot land
-- between the workspace-scoped validation and the attachment insert.
SELECT id FROM issue
WHERE id = $1 AND workspace_id = $2
FOR KEY SHARE;

-- name: LockIssueForWrite :one
-- Lock the issue before writing an attachment or reaction row, matching the
-- order used by issue teardown. This also lets concurrent duplicate reaction
-- adds wait before AddIssueReaction takes its statement snapshot.
--
-- FOR NO KEY UPDATE conflicts with issue revision bumps and still allows
-- foreign-key checks. FOR KEY SHARE would let a concurrent CreateComment
-- lock the issue while waiting for an attachment that this transaction
-- holds, deadlocking when this transaction tries to bump the revision.
SELECT id FROM issue
WHERE id = $1 AND workspace_id = $2
FOR NO KEY UPDATE;

-- name: LockIssueForDescriptionUpdate :one
-- Serialize field-baseline checks and combined attachment binding on the
-- owner row. The handler merges channel media that landed after the editor's
-- submitted base, updates the issue, and binds this request's attachments in
-- the same transaction while holding this lock.
SELECT * FROM issue
WHERE id = $1 AND workspace_id = $2
FOR UPDATE;

-- name: MaterializeIssueChannelMediaMarkdown :one
-- Detached channel media resolves after /issue creation. When the description
-- still equals the exact creation-time base, replace its inline placeholders
-- with the fully composed Markdown so rich-text ordering survives. If a user
-- edited concurrently (or the adapter has no inline layout), append instead;
-- preserving user-authored bytes takes precedence over layout fidelity.
-- This is asynchronous system materialization, not a new user action, so it
-- intentionally preserves last_activity_at while still advancing revision.
-- The result is held to the description limit (max_chars, from
-- fieldlimit.IssueDescriptionMaxChars), allowing one that does not grow a
-- description already over it. When it does not fit, no row is returned: the
-- attachments stay linked to the issue, only their Markdown is left out.
WITH candidate AS MATERIALIZED (
    -- Locked as the UPDATE below would lock it, so the result is computed
    -- from the row being written rather than the statement's snapshot.
    SELECT
        src.id,
        COALESCE(src.description, '') AS current_description,
        CASE
            WHEN sqlc.narg('base_description')::text IS NOT NULL
                 AND COALESCE(src.description, '') = sqlc.narg('base_description')::text
                THEN sqlc.arg('description')::text
            WHEN src.description IS NULL OR src.description = '' THEN sqlc.arg(markdown)::text
            ELSE src.description || E'\n\n' || sqlc.arg(markdown)::text
        END AS next_description
    FROM issue AS src
    WHERE src.id = sqlc.arg(id)
      AND src.workspace_id = sqlc.arg(workspace_id)
    FOR NO KEY UPDATE
)
UPDATE issue AS i
SET description = c.next_description,
    revision = i.revision + 1,
    description_revision = i.description_revision + 1,
    updated_at = now()
FROM candidate c
WHERE i.id = c.id
  AND char_length(c.next_description) <= GREATEST(sqlc.arg(max_chars)::int, char_length(c.current_description))
RETURNING i.*;

-- name: LockIssueForDelete :one
-- Issue deletion must collect every attachment URL after it has won the same
-- row-lock race used by channel media binding. FOR UPDATE conflicts with the
-- binder's FOR KEY SHARE: either bind commits first and its URL is collected,
-- or delete commits first and the binder leaves its durable intent for cleanup.
SELECT id FROM issue
WHERE id = $1 AND workspace_id = $2
FOR UPDATE;

-- name: DetachDirectChildIssues :many
UPDATE issue
SET parent_issue_id = NULL,
    stage = NULL,
    revision = revision + 1,
    updated_at = now(),
    last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
WHERE workspace_id = sqlc.arg(workspace_id)
  AND parent_issue_id = sqlc.arg(parent_issue_id)
  AND NOT COALESCE(id = ANY(sqlc.arg(excluded_issue_ids)::uuid[]), false)
RETURNING *;

-- name: CreateIssue :one
-- Takes the workspace write fence (see LockWorkspaceForDelete). project_id
-- has no foreign key to lean on either (MUL-11572): the statement also takes
-- the FOR KEY SHARE lock on the project that the key used to take, after the
-- workspace's, and writes no row (pgx.ErrNoRows) once the project is gone.
-- The same goes for a parent (MUL-11573): an issue delete holds its issue FOR
-- UPDATE while it detaches the children, so a sub-issue created under a parent
-- that is being deleted waits for the delete and then is not created rather
-- than pointing at a deleted parent.
INSERT INTO issue (
    workspace_id, title, description, status, priority,
    assignee_type, assignee_id, creator_type, creator_id,
    parent_issue_id, position, start_date, due_date, number, project_id,
    stage, properties, last_activity_at, id
)
SELECT
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15,
    sqlc.narg('stage'), COALESCE(sqlc.narg('properties')::jsonb, '{}'::jsonb), now(), COALESCE(sqlc.narg('id')::uuid, gen_random_uuid())
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
  AND ($15::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project WHERE project.id = $15 AND project.workspace_id = $1 FOR KEY SHARE
  ))
  AND ($10::uuid IS NULL
       OR EXISTS (SELECT 1 FROM issue parent WHERE parent.id = $10 FOR KEY SHARE))
RETURNING *;

-- name: GetIssueByNumber :one
SELECT * FROM issue
WHERE workspace_id = $1 AND number = $2;

-- name: GetIssueByNumberWithoutDescription :one
-- GetIssueByNumber with the description column replaced by NULL (see
-- GetIssueInWorkspaceWithoutDescription).
SELECT id, workspace_id, title, NULL::text AS description, status, priority,
       assignee_type, assignee_id, creator_type, creator_id, parent_issue_id,
       acceptance_criteria, context_refs, position, due_date, created_at,
       updated_at, number, project_id, origin_type, origin_id, first_executed_at,
       start_date, metadata, stage, properties, revision, last_activity_at,
       triage_state, duplicate_of_issue_id, requester_user_id, description_revision
FROM issue
WHERE workspace_id = $1 AND number = $2;

-- name: GetDeletedIssueNumber :one
-- The tombstone lookup behind the identifier form of GET /api/issues/{id}:
-- when the live GetIssueByNumber misses, the detail endpoint falls through
-- here so a deleted identifier answers with its number and deletion time
-- while a never-issued number (no row here either) stays not-found. Callers
-- must resolve the workspace and match its own prefix first, exactly like
-- resolveIssueByIdentifier does for live rows.
SELECT number, deleted_at FROM deleted_issue
WHERE workspace_id = $1 AND number = $2;

-- name: UpdateIssue :one
WITH wakeup_source AS MATERIALIZED (SELECT set_config('multica.source_task_id', COALESCE(sqlc.narg('source_task_id')::uuid::text, ''), true)), candidate AS MATERIALIZED (
    -- FOR UPDATE, so every next_* value below is computed from the row this
    -- statement is about to write rather than from the snapshot the statement
    -- started with. Without it a write that waits here behind a concurrent one
    -- resumes with stale values and writes them back: an ordinary priority edit
    -- could restore a duplicate mark another transaction had just cleared, and
    -- did_change/did_activity would be decided against the pre-wait row too.
    -- Materialized so the locking clause is never inlined away.
    SELECT
        i.*,
        COALESCE(sqlc.narg('title')::text, i.title) AS next_title,
        COALESCE(sqlc.narg('description')::text, i.description) AS next_description,
        COALESCE(sqlc.narg('status')::text, i.status) AS next_status,
        COALESCE(sqlc.narg('priority')::text, i.priority) AS next_priority,
        sqlc.narg('assignee_type')::text AS next_assignee_type,
        sqlc.narg('assignee_id')::uuid AS next_assignee_id,
        CASE
            -- An explicit position wins. Cross-column drag-and-drop sends
            -- status and position together and means the slot it dropped on.
            WHEN sqlc.narg('position')::double precision IS NOT NULL
                THEN sqlc.narg('position')::double precision
            -- position ranks an issue *within* its (workspace, status)
            -- column, so it stops meaning anything the moment the column
            -- changes: the value that put the issue on top of Todo lands it
            -- below every hand-dragged issue in Done. Re-rank to the top of
            -- the destination, the same policy new issues get from
            -- NextTopPosition. Keep the two in sync.
            --
            -- Two status changes running at once can read the same MIN and
            -- claim one slot. Every position-ordered query carries a unique
            -- final key (created_at DESC, id DESC), so a tie leaves the
            -- relative order of simultaneous moves arbitrary but never
            -- unstable across pages. Creation avoids the tie by computing its
            -- min under the workspace counter lock; a status change holds no
            -- such lock and is not worth taking one for.
            WHEN i.status IS DISTINCT FROM COALESCE(sqlc.narg('status')::text, i.status)
                THEN (
                    SELECT COALESCE(MIN(target.position), 0) - 1
                    FROM issue AS target
                    WHERE target.workspace_id = i.workspace_id
                      AND target.status = sqlc.narg('status')::text
                )
            ELSE i.position
        END AS next_position,
        sqlc.narg('start_date')::date AS next_start_date,
        sqlc.narg('due_date')::date AS next_due_date,
        sqlc.narg('parent_issue_id')::uuid AS next_parent_issue_id,
        sqlc.narg('project_id')::uuid AS next_project_id,
        sqlc.narg('stage')::integer AS next_stage,
        -- A supplied pointer marks the issue (the handler also sets cancelled).
        -- Otherwise a mark only survives a write that leaves an already
        -- cancelled issue cancelled. Every other write drops it: reopening is
        -- how a mark is removed, and re-entering cancelled does not revive a
        -- pointer that a server predating this rule left on a reopened issue.
        CASE
            WHEN sqlc.narg('duplicate_of_issue_id')::uuid IS NOT NULL
                THEN sqlc.narg('duplicate_of_issue_id')::uuid
            WHEN i.status = 'cancelled' AND COALESCE(sqlc.narg('status')::text, i.status) = 'cancelled'
                THEN i.duplicate_of_issue_id
            ELSE NULL
        END AS next_duplicate_of_issue_id
    FROM issue AS i
    WHERE i.id = $1
      AND (sqlc.narg('expected_revision')::bigint IS NULL OR i.revision = sqlc.narg('expected_revision')::bigint)
    FOR UPDATE
), changed AS (
    SELECT
        candidate.*,
        ROW(
            title, description, status, priority, assignee_type, assignee_id,
            position, start_date, due_date, parent_issue_id, project_id, stage,
            duplicate_of_issue_id
        ) IS DISTINCT FROM ROW(
            next_title, next_description, next_status, next_priority,
            next_assignee_type, next_assignee_id, next_position, next_start_date,
            next_due_date, next_parent_issue_id, next_project_id, next_stage,
            next_duplicate_of_issue_id
        ) AS did_change,
        ROW(
            title, description, status, priority, assignee_type, assignee_id,
            start_date, due_date, parent_issue_id, project_id, stage,
            duplicate_of_issue_id
        ) IS DISTINCT FROM ROW(
            next_title, next_description, next_status, next_priority,
            next_assignee_type, next_assignee_id, next_start_date, next_due_date,
            next_parent_issue_id, next_project_id, next_stage,
            next_duplicate_of_issue_id
        ) AS did_activity
    FROM candidate
)
UPDATE issue AS i SET
    title = changed.next_title,
    description = changed.next_description,
    status = changed.next_status,
    priority = changed.next_priority,
    assignee_type = changed.next_assignee_type,
    assignee_id = changed.next_assignee_id,
    position = changed.next_position,
    start_date = changed.next_start_date,
    due_date = changed.next_due_date,
    parent_issue_id = changed.next_parent_issue_id,
    project_id = changed.next_project_id,
    stage = changed.next_stage,
    duplicate_of_issue_id = changed.next_duplicate_of_issue_id,
    revision = i.revision + changed.did_change::integer,
    description_revision = i.description_revision
        + (changed.next_description IS DISTINCT FROM changed.description)::integer,
    last_activity_at = CASE WHEN changed.did_activity
        THEN GREATEST(COALESCE(i.last_activity_at, i.updated_at), now())
        ELSE i.last_activity_at
    END,
    updated_at = CASE WHEN changed.did_change THEN now() ELSE i.updated_at END
FROM changed CROSS JOIN wakeup_source
WHERE i.id = changed.id
  -- Re-check the precondition on the row version that UPDATE actually locks.
  -- Under READ COMMITTED, concurrent statements may both populate candidate
  -- from the same snapshot; EvalPlanQual re-evaluates this target-row predicate
  -- after waiting for the first writer, leaving the stale writer with 0 rows.
  AND (sqlc.narg('expected_revision')::bigint IS NULL OR i.revision = sqlc.narg('expected_revision')::bigint)
  -- project_id has no foreign key to lean on (MUL-11572): moving the issue
  -- into a project takes the FOR KEY SHARE lock on it that the key used to
  -- take, after the issue row (candidate), and writes nothing (pgx.ErrNoRows)
  -- once the project is gone. Like the key, an unchanged project is not
  -- checked.
  AND (
    changed.next_project_id IS NULL
    OR changed.next_project_id IS NOT DISTINCT FROM changed.project_id
    OR EXISTS (
      SELECT 1 FROM project
      WHERE project.id = changed.next_project_id AND project.workspace_id = changed.workspace_id
      FOR KEY SHARE
    )
  )
  -- A new parent takes the FOR KEY SHARE lock the issue.parent_issue_id
  -- foreign key used to take (MUL-11573) the same way: moving an issue under a
  -- parent that is being deleted waits for the delete and then writes nothing.
  AND (changed.next_parent_issue_id IS NULL
       OR changed.next_parent_issue_id IS NOT DISTINCT FROM changed.parent_issue_id
       OR EXISTS (SELECT 1 FROM issue parent WHERE parent.id = changed.next_parent_issue_id FOR KEY SHARE))
RETURNING i.*;

-- name: UpdateIssueStatus :one
-- Workspace_id in the WHERE clause is a SQL-layer tenant guard; see DeleteIssue.
-- Repositioning lives here rather than in the callers (GitHub sync, agent task
-- completion) so a status write cannot land without one: an issue carrying its
-- old column's rank into a new column is the bug this guards against. See the
-- next_position CASE in UpdateIssue for the policy.
WITH wakeup_source AS MATERIALIZED (SELECT set_config('multica.source_task_id', COALESCE(sqlc.narg('source_task_id')::uuid::text, ''), true))
UPDATE issue AS i SET
    status = $2,
    -- Same rule as UpdateIssue: a mark only survives cancelled -> cancelled.
    -- Background writers (GitHub, task recovery) go through here, so they
    -- cannot leave a pointer on a reopened issue.
    duplicate_of_issue_id = CASE WHEN $2 = 'cancelled' AND i.status = 'cancelled' THEN i.duplicate_of_issue_id ELSE NULL END,
    position = CASE WHEN i.status IS DISTINCT FROM $2 THEN (
        SELECT COALESCE(MIN(target.position), 0) - 1
        FROM issue AS target
        WHERE target.workspace_id = i.workspace_id
          AND target.status = $2
    ) ELSE i.position END,
    revision = i.revision + CASE WHEN i.status IS DISTINCT FROM $2 THEN 1 ELSE 0 END,
    last_activity_at = CASE WHEN i.status IS DISTINCT FROM $2
        THEN GREATEST(COALESCE(i.last_activity_at, i.updated_at), now())
        ELSE i.last_activity_at
    END,
    updated_at = now()
FROM wakeup_source
WHERE i.id = $1 AND i.workspace_id = $3
RETURNING i.*;

-- name: LockIssuesForDuplicateMark :many
-- Locks the issue being marked and its target, in id order, before the mark is
-- validated. Two marks that share an issue (A -> B racing B -> A, or C -> A
-- racing A -> B) then run one after the other, so the second one validates
-- against what the first wrote. A target outside the workspace is not returned.
-- is_duplicate applies the same validity rule as the reads below.
SELECT i.id,
       (i.status = 'cancelled' AND EXISTS (
           SELECT 1 FROM issue AS original
           WHERE original.id = i.duplicate_of_issue_id
             AND original.workspace_id = i.workspace_id
       ))::boolean AS is_duplicate
FROM issue AS i
WHERE i.workspace_id = sqlc.arg('workspace_id')
  AND i.id = ANY(sqlc.arg('issue_ids')::uuid[])
ORDER BY i.id
FOR UPDATE OF i;

-- A mark only counts while the duplicate is cancelled and its original still
-- exists. Writes keep that true, but a server predating this feature (after a
-- rollback that kept the column) can reopen a duplicate or delete an original
-- without touching the pointer, so every read applies the rule itself.

-- name: IssueHasDuplicates :one
SELECT EXISTS (
    SELECT 1 FROM issue
    WHERE workspace_id = sqlc.arg('workspace_id')
      AND duplicate_of_issue_id = sqlc.arg('issue_id')::uuid
      AND status = 'cancelled'
) AS has_duplicates;

-- name: ListIssueDuplicates :many
SELECT * FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')
  AND duplicate_of_issue_id = sqlc.arg('issue_id')::uuid
  AND status = 'cancelled'
ORDER BY created_at ASC, id ASC;

-- name: GetIssueRefInWorkspace :one
-- The summary a duplicate's response carries for its original (MUL-7349).
SELECT id, number, title, status FROM issue
WHERE id = $1 AND workspace_id = $2;

-- name: ListIssueRefsInWorkspace :many
-- GetIssueRefInWorkspace for a page: every original the page's duplicates
-- point at, in one read.
SELECT id, number, title, status, project_id FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')
  AND id = ANY(sqlc.arg('ids')::uuid[]);

-- name: ClearIssueDuplicatesOf :many
-- Deleting an issue clears the pointers of its duplicates, the way deleting a
-- parent detaches its children. They stay cancelled. Issues deleted in the
-- same batch are skipped.
UPDATE issue
SET duplicate_of_issue_id = NULL,
    revision = revision + 1,
    updated_at = now(),
    last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now())
WHERE workspace_id = sqlc.arg(workspace_id)
  AND duplicate_of_issue_id = sqlc.arg(issue_id)::uuid
  AND NOT COALESCE(id = ANY(sqlc.arg(excluded_issue_ids)::uuid[]), false)
RETURNING *;

-- name: CreateIssueWithOrigin :one
-- Takes the workspace write fence (see LockWorkspaceForDelete) and locks the
-- project and the parent as CreateIssue does.
INSERT INTO issue (
    workspace_id, title, description, status, priority,
    assignee_type, assignee_id, creator_type, creator_id,
    parent_issue_id, position, start_date, due_date, number, project_id,
    origin_type, origin_id, stage, properties, last_activity_at, id, requester_user_id
)
SELECT
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15,
    sqlc.narg('origin_type'), sqlc.narg('origin_id'), sqlc.narg('stage'), COALESCE(sqlc.narg('properties')::jsonb, '{}'::jsonb), now(), COALESCE(sqlc.narg('id')::uuid, gen_random_uuid()), sqlc.narg('requester_user_id')
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
  AND ($15::uuid IS NULL OR EXISTS (
    SELECT 1 FROM project WHERE project.id = $15 AND project.workspace_id = $1 FOR KEY SHARE
  ))
  AND ($10::uuid IS NULL
       OR EXISTS (SELECT 1 FROM issue parent WHERE parent.id = $10 FOR KEY SHARE))
RETURNING *;

-- name: LockIssueDuplicateKey :exec
SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0));

-- name: FindActiveDuplicateIssue :one
SELECT * FROM issue
WHERE workspace_id = $1
  -- Negate only known terminal keys so an unknown legacy key remains active.
  AND NOT (status = ANY(sqlc.arg('terminal_status_keys')::text[]))
  -- An entry waiting in Triage has not been taken on, so it never blocks
  -- someone filing the same work; a duplicate there is resolved by merging
  -- it out of Triage (MUL-7189 §2.6).
  AND triage_state IS NULL
  AND project_id IS NOT DISTINCT FROM sqlc.arg('project_id')::uuid
  AND parent_issue_id IS NOT DISTINCT FROM sqlc.arg('parent_issue_id')::uuid
  AND lower(btrim(regexp_replace(title, '[[:space:]]+', ' ', 'g'))) = sqlc.arg('normalized_title')
ORDER BY created_at ASC
LIMIT 1;

-- name: FindRecentAutopilotDuplicateIssue :one
SELECT i.* FROM issue i
WHERE i.workspace_id = $1
  -- Negate only known terminal keys so an unknown legacy key remains active.
  AND NOT (i.status = ANY(sqlc.arg('terminal_status_keys')::text[]))
  -- An entry waiting in Triage has not been taken on, so it never blocks
  -- someone filing the same work; a duplicate there is resolved by merging
  -- it out of Triage (MUL-7189 §2.6).
  AND i.triage_state IS NULL
  AND i.origin_type = 'autopilot'
  AND i.origin_id = $2
  AND i.project_id IS NOT DISTINCT FROM sqlc.arg('project_id')::uuid
  AND lower(btrim(regexp_replace(i.title, '[[:space:]]+', ' ', 'g'))) = sqlc.arg('normalized_title')
  AND i.created_at >= sqlc.arg('created_after')::timestamptz
  AND EXISTS (
    SELECT 1
    FROM autopilot_run r
    WHERE r.issue_id = i.id
      AND r.autopilot_id = i.origin_id
      AND r.status IN ('issue_created', 'running', 'completed')
  )
ORDER BY i.created_at ASC
LIMIT 1;

-- name: DeleteIssueDependents :exec
-- Does what the dropped foreign keys to the issue did when it was deleted
-- (MUL-11573, MUL-11577): every row that names
-- the issue is deleted, except autopilot runs, which keep their history with
-- issue_id cleared. The issue's comments go with what hangs off them: their
-- reactions and attachments, and the trigger_comment_id of any task they
-- triggered. The issue's tasks are not here; the caller deletes them first, a
-- bounded page at a time (deleteOwnerTasks), because one issue can own more
-- task transcript than a single statement should delete.
--
-- The caller holds the issue FOR UPDATE (LockIssueForDelete). Every writer of
-- these rows takes FOR KEY SHARE on the issue (or on the comment, for comment
-- reactions and attachments) in the writing statement or an earlier one of
-- its transaction, so a write that got in first has committed before this
-- statement reads and one that waits finds the issue gone and writes nothing.
--
-- Same workspace-checked target as DeleteIssue. Every arm is an index lookup
-- on the child's issue or comment key: this runs once per deleted issue while
-- the workspace's issue-blocker graph lock is held (MUL-11359).
--
-- The issue's wakeups go in this statement too. Deleting comments,
-- attachments, reactions and labels fires the wakeup capture triggers; they
-- are AFTER triggers, so they run once the whole statement is done, find no
-- wakeup left and record nothing for an issue that is going away.
WITH target AS (
    SELECT issue.id FROM issue WHERE issue.id = $1 AND issue.workspace_id = $2
),
cleared_wakeup_receipts AS (
    DELETE FROM issue_wakeup_receipt
    WHERE wakeup_id IN (SELECT issue_wakeup.id FROM issue_wakeup WHERE issue_wakeup.issue_id IN (SELECT target.id FROM target))
),
cleared_wakeups AS (
    DELETE FROM issue_wakeup WHERE issue_id IN (SELECT target.id FROM target)
),
target_comments AS MATERIALIZED (
    SELECT comment.id FROM comment WHERE comment.issue_id IN (SELECT target.id FROM target)
),
deleted_comment_reactions AS (
    DELETE FROM comment_reaction WHERE comment_id IN (SELECT target_comments.id FROM target_comments)
),
-- A comment attachment normally carries the issue id too and goes with the
-- issue's attachments below; this arm takes the ones that do not.
deleted_comment_attachments AS (
    DELETE FROM attachment
    WHERE comment_id IN (SELECT target_comments.id FROM target_comments)
      AND attachment.issue_id IS DISTINCT FROM $1
),
detached_trigger_comments AS (
    UPDATE agent_task_queue SET trigger_comment_id = NULL
    WHERE trigger_comment_id IN (SELECT target_comments.id FROM target_comments)
),
deleted_attachments AS (
    DELETE FROM attachment WHERE issue_id IN (SELECT target.id FROM target)
),
deleted_activity AS (
    DELETE FROM activity_log WHERE issue_id IN (SELECT target.id FROM target)
),
deleted_inbox AS (
    DELETE FROM inbox_item WHERE issue_id IN (SELECT target.id FROM target)
),
-- Two arms, one per index: an OR of the two columns would scan the table.
deleted_dependencies AS (
    DELETE FROM issue_dependency WHERE issue_id IN (SELECT target.id FROM target)
),
deleted_dependents AS (
    DELETE FROM issue_dependency
    WHERE depends_on_issue_id IN (SELECT target.id FROM target)
      AND issue_dependency.issue_id <> $1
),
deleted_pull_request_links AS (
    DELETE FROM issue_pull_request WHERE issue_id IN (SELECT target.id FROM target)
),
deleted_reactions AS (
    DELETE FROM issue_reaction WHERE issue_id IN (SELECT target.id FROM target)
),
deleted_subscribers AS (
    DELETE FROM issue_subscriber WHERE issue_id IN (SELECT target.id FROM target)
),
deleted_labels AS (
    DELETE FROM issue_to_label WHERE issue_id IN (SELECT target.id FROM target)
),
detached_autopilot_runs AS (
    UPDATE autopilot_run SET issue_id = NULL WHERE issue_id IN (SELECT target.id FROM target)
)
DELETE FROM comment WHERE comment.id IN (SELECT target_comments.id FROM target_comments);

-- name: DeleteIssue :exec
-- Defense-in-depth: the workspace_id predicate makes the tenant invariant a
-- SQL-layer guarantee rather than a handler-layer one. Handler loaders
-- (loadIssueForUser / GetIssueInWorkspace) already enforce membership today,
-- but a future loader bypass or a new caller skipping the loader would be
-- silently catastrophic without this guard. See incident #1661.
--
-- No foreign key cleans up after the issue (MUL-11577): the caller deletes the
-- issue's tasks and runs DeleteIssueDependents first, in the same transaction
-- (deleteIssueRows). That also clears the issue's wakeups.
--
-- issue_vcs_pull_request (migration 213) has no FK to issue, so the link rows
-- are not cascaded away. Sweep them here so they go atomically with the issue.
-- The mirrored PR rows themselves belong to the connection, not the issue, so
-- they persist (matching the GitHub link behaviour).
--
-- The sweep MUST route through the same workspace-checked target as the issue
-- delete: deleting links by bare issue_id would drop another tenant's link rows
-- when a caller passes a foreign issue_id with its own workspace_id (the issue
-- itself is correctly untouched, but the links are already gone) — the exact
-- cross-tenant leak the #1661 guard above exists to prevent.
--
-- The tombstone INSERT (recorded_tombstone) reads the same workspace-checked
-- target, so it can only ever record the deleted issue's own workspace and
-- number — inheriting the #1661 guard rather than re-deriving it.
WITH target AS (
    SELECT issue.id, issue.number FROM issue WHERE issue.id = $1 AND issue.workspace_id = $2
),
recorded_tombstone AS (
    -- A hard delete destroys the only proof that this number was ever issued,
    -- which made a deleted identifier indistinguishable from a never-issued
    -- one (#9070). Record the number in the same transaction so the detail
    -- endpoint can answer a deleted identifier with a tombstone. Numbers are
    -- never reused (the per-workspace counter only increments), so
    -- (workspace_id, number) cannot collide; ON CONFLICT keeps a retried
    -- delete of the same issue idempotent.
    INSERT INTO deleted_issue (workspace_id, number)
    SELECT $2, number FROM target
    ON CONFLICT DO NOTHING
),
cleared_blockers AS (
 DELETE FROM issue_blocker WHERE workspace_id=$2 AND (issue_id IN (SELECT target.id FROM target) OR blocker_issue_id IN (SELECT target.id FROM target))
),
-- The deletes below run while the caller holds the workspace's issue-blocker
-- graph lock, so each one must be an index lookup on issue_id (MUL-11359). The
-- child events are cleared in two CTEs: an OR of the two subqueries cannot use
-- either index and scans the whole table.
cleared_child_events_as_parent AS (
 DELETE FROM issue_child_event WHERE parent_id IN (SELECT target.id FROM target)
),
cleared_child_events_as_child AS (
 DELETE FROM issue_child_event WHERE child_id IN (SELECT target.id FROM target)
),
cleared_task_supplements AS (
 DELETE FROM task_supplement WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_task_supplement_capabilities AS (
 DELETE FROM task_supplement_capability WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_vcs_pr_links AS (
    DELETE FROM issue_vcs_pull_request WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_pr_automation AS (
    DELETE FROM issue_pr_automation WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_pr_exclusions AS (
    DELETE FROM issue_pull_request_exclusion WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_unread AS (
    DELETE FROM issue_unread WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_notify_cursor AS (
    DELETE FROM issue_notify_cursor WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_environments AS (
    DELETE FROM issue_environment WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_environment_commands AS (
    DELETE FROM issue_environment_command WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_environment_configs AS (
    DELETE FROM issue_environment_config WHERE issue_id IN (SELECT target.id FROM target)
),
-- task_context_receipt has no FK. The caller deletes the issue's tasks before
-- this, through DeleteTaskBatch, which sweeps their receipts by task_id; this
-- arm takes the rest by the issue_id copied onto each row.
cleared_task_context_receipts AS (
    DELETE FROM task_context_receipt WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_description_collab_state AS (
    DELETE FROM issue_description_collab_state WHERE issue_id IN (SELECT target.id FROM target)
),
cleared_description_revisions AS (
    DELETE FROM issue_description_revision WHERE issue_id IN (SELECT target.id FROM target)
)
DELETE FROM issue WHERE issue.id IN (SELECT target.id FROM target);

-- name: ListOpenIssues :many
-- See ListIssues for the semantics of involves_user_id (mirrors the 2-branch
-- filter; member-direct assignment is intentionally excluded).
-- description is always NULL: the list does not return it, so the large
-- column is never read from storage.
SELECT i.id, i.workspace_id, i.title, NULL::text AS description, i.status, i.priority,
       i.assignee_type, i.assignee_id, i.creator_type, i.creator_id, i.requester_user_id,
       i.parent_issue_id, i.position, i.start_date, i.due_date, i.created_at, i.updated_at, i.last_activity_at, i.number, i.project_id, i.metadata, i.stage, i.properties,
       i.revision, i.duplicate_of_issue_id
FROM issue i
WHERE i.workspace_id = $1
 AND (NOT sqlc.arg(blocked_only)::boolean OR issue_has_open_blockers(i.workspace_id,i.id))
  -- Negate only known terminal keys so an unknown legacy key remains visible.
  AND NOT (i.status = ANY(sqlc.arg('terminal_status_keys')::text[]))
  AND (sqlc.narg('priority')::text IS NULL OR i.priority = sqlc.narg('priority'))
  AND (sqlc.narg('assignee_id')::uuid IS NULL OR i.assignee_id = sqlc.narg('assignee_id'))
  AND (sqlc.narg('assignee_ids')::uuid[] IS NULL OR i.assignee_id = ANY(sqlc.narg('assignee_ids')::uuid[]))
  AND (sqlc.narg('creator_id')::uuid IS NULL OR i.creator_id = sqlc.narg('creator_id'))
  AND (sqlc.narg('created_by_user_id')::uuid IS NULL OR (i.creator_type = 'member' AND i.creator_id = sqlc.narg('created_by_user_id')) OR i.requester_user_id = sqlc.narg('created_by_user_id'))
  AND (sqlc.narg('project_id')::uuid IS NULL OR i.project_id = sqlc.narg('project_id'))
  -- MUL-8472: private projects the caller cannot see.
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
  AND (sqlc.narg('metadata_filter')::jsonb IS NULL OR i.metadata @> sqlc.narg('metadata_filter')::jsonb)
  -- properties_filter is a jsonb array of groups, each group an array of
  -- patterns (built by parsePropertiesFilterParam): the issue must match at
  -- least one pattern from EVERY group (AND of ORs). Three pattern shapes:
  --   {"__none__": "<definitionId>"}                         — "no value" marker;
  --   {"<definitionId>": <value>, ...}                        — containment;
  --   {"__op__": "<op>", "def": "<id>", "value": "<v>"}       — scalar operator
  -- (contains / gt / gte / lt / lte / before / after), where the contains
  -- value arrives already ILIKE-escaped and the op was validated in Go, so
  -- the per-op branches below only ever see legal values. A contains pattern
  -- additionally carries "prefilter" when its needle survives jsonb text
  -- serialization intact; the clause it enables is redundant by construction
  -- (prefilterableContainsNeedle in property.go) and stays here so both renderings
  -- of the filter keep matching row for row. The correlated form skips the GIN
  -- index, which is fine here: open_only is an unpaginated workspace scan. The
  -- terminal-status predicate intentionally remains a filter rather than a
  -- positive index narrowing so unknown legacy status keys stay visible.
  AND (
    sqlc.narg('properties_filter')::jsonb IS NULL
    OR NOT EXISTS (
      SELECT 1
      FROM jsonb_array_elements(sqlc.narg('properties_filter')::jsonb) AS pf(alternatives)
      WHERE NOT EXISTS (
        SELECT 1
        FROM jsonb_array_elements(pf.alternatives) AS alt(pattern)
        WHERE (alt.pattern ? '__none__' AND NOT (i.properties ? (alt.pattern ->> '__none__')))
           OR (NOT (alt.pattern ? '__none__') AND NOT (alt.pattern ? '__op__')
               AND i.properties @> alt.pattern)
           OR (alt.pattern ? '__op__'
               AND i.properties ->> (alt.pattern ->> 'def') IS NOT NULL
               AND (
                 (alt.pattern ->> '__op__' = 'contains'
                  AND (NOT (alt.pattern ? 'prefilter')
                       OR LOWER(i.properties::text) LIKE LOWER('%' || (alt.pattern ->> 'prefilter') || '%'))
                  AND jsonb_typeof(i.properties -> (alt.pattern ->> 'def')) = 'string'
                  AND (i.properties ->> (alt.pattern ->> 'def')) ILIKE '%' || (alt.pattern ->> 'value') || '%')
                 OR (alt.pattern ->> '__op__' = 'gt'
                  AND CASE WHEN jsonb_typeof(i.properties -> (alt.pattern ->> 'def')) = 'number'
                    THEN (i.properties ->> (alt.pattern ->> 'def'))::numeric END > (alt.pattern ->> 'value')::numeric)
                 OR (alt.pattern ->> '__op__' = 'gte'
                  AND CASE WHEN jsonb_typeof(i.properties -> (alt.pattern ->> 'def')) = 'number'
                    THEN (i.properties ->> (alt.pattern ->> 'def'))::numeric END >= (alt.pattern ->> 'value')::numeric)
                 OR (alt.pattern ->> '__op__' = 'lt'
                  AND CASE WHEN jsonb_typeof(i.properties -> (alt.pattern ->> 'def')) = 'number'
                    THEN (i.properties ->> (alt.pattern ->> 'def'))::numeric END < (alt.pattern ->> 'value')::numeric)
                 OR (alt.pattern ->> '__op__' = 'lte'
                  AND CASE WHEN jsonb_typeof(i.properties -> (alt.pattern ->> 'def')) = 'number'
                    THEN (i.properties ->> (alt.pattern ->> 'def'))::numeric END <= (alt.pattern ->> 'value')::numeric)
                 OR (alt.pattern ->> '__op__' = 'before'
                  AND jsonb_typeof(i.properties -> (alt.pattern ->> 'def')) = 'string'
                  AND i.properties ->> (alt.pattern ->> 'def') < (alt.pattern ->> 'value'))
                 OR (alt.pattern ->> '__op__' = 'after'
                  AND jsonb_typeof(i.properties -> (alt.pattern ->> 'def')) = 'string'
                  AND i.properties ->> (alt.pattern ->> 'def') > (alt.pattern ->> 'value'))
               ))
      )
    )
  )
  AND (
    sqlc.narg('involves_user_id')::uuid IS NULL
    OR (i.assignee_type = 'agent' AND i.assignee_id IN (
          SELECT a.id FROM agent a
           WHERE a.workspace_id = $1
             AND a.owner_id     = sqlc.narg('involves_user_id')::uuid
    ))
    OR (i.assignee_type = 'squad' AND i.assignee_id IN (
          SELECT s.id
            FROM squad s
            JOIN agent a ON a.id = s.leader_id
           WHERE s.workspace_id = $1
             AND a.workspace_id = $1
             AND a.owner_id     = sqlc.narg('involves_user_id')::uuid
    ))
  )
ORDER BY i.position ASC, i.created_at DESC;

-- name: CountIssues :one
-- See ListIssues for the semantics of involves_user_id.
SELECT count(*) FROM issue i
WHERE i.workspace_id = $1
  AND (sqlc.narg('status')::text IS NULL OR i.status = sqlc.narg('status'))
  AND (sqlc.narg('priority')::text IS NULL OR i.priority = sqlc.narg('priority'))
  AND (sqlc.narg('assignee_id')::uuid IS NULL OR i.assignee_id = sqlc.narg('assignee_id'))
  AND (sqlc.narg('assignee_ids')::uuid[] IS NULL OR i.assignee_id = ANY(sqlc.narg('assignee_ids')::uuid[]))
  AND (sqlc.narg('creator_id')::uuid IS NULL OR i.creator_id = sqlc.narg('creator_id'))
  AND (sqlc.narg('created_by_user_id')::uuid IS NULL OR (i.creator_type = 'member' AND i.creator_id = sqlc.narg('created_by_user_id')) OR i.requester_user_id = sqlc.narg('created_by_user_id'))
  AND (sqlc.narg('project_id')::uuid IS NULL OR i.project_id = sqlc.narg('project_id'))
  -- MUL-8472: private projects the caller cannot see.
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
  AND (sqlc.narg('scheduled')::bool IS NULL OR (i.start_date IS NOT NULL OR i.due_date IS NOT NULL))
  AND (sqlc.narg('metadata_filter')::jsonb IS NULL OR i.metadata @> sqlc.narg('metadata_filter')::jsonb)
  AND (
    sqlc.narg('involves_user_id')::uuid IS NULL
    OR (i.assignee_type = 'agent' AND i.assignee_id IN (
          SELECT a.id FROM agent a
           WHERE a.workspace_id = $1
             AND a.owner_id     = sqlc.narg('involves_user_id')::uuid
    ))
    OR (i.assignee_type = 'squad' AND i.assignee_id IN (
          SELECT s.id
            FROM squad s
            JOIN agent a ON a.id = s.leader_id
           WHERE s.workspace_id = $1
             AND a.workspace_id = $1
             AND a.owner_id     = sqlc.narg('involves_user_id')::uuid
    ))
  );

-- name: ListChildIssues :many
-- Order by number ASC so sub-issues display in stable creation order
-- (oldest first), matching how a parent's plan reads top-to-bottom. The
-- position column is computed per-(workspace, status) by NextTopPosition,
-- not relative to siblings, so ordering by it interleaves children
-- unpredictably across batches and statuses; number is a per-workspace
-- monotonic counter and is sibling-stable.
SELECT * FROM issue
WHERE parent_issue_id = $1
ORDER BY number ASC;

-- name: ListChildrenByParents :many
-- Batched variant of ListChildIssues: returns all children for the given
-- parent set in one round trip. Used by Swimlane to avoid an N+1 fan-out
-- (one request per visible parent lane). Result is grouped client-side by
-- parent_issue_id; the workspace filter is also enforced so callers can't
-- enumerate children of parents in workspaces they don't belong to.
-- Within each parent, order by number ASC for the same sibling-stable
-- creation order as ListChildIssues.
SELECT * FROM issue
WHERE workspace_id = sqlc.arg('workspace_id')
  AND parent_issue_id = ANY(sqlc.arg('parent_ids')::uuid[])
ORDER BY parent_issue_id, number ASC;

-- name: GetIssueByOrigin :one
-- Finds the issue stamped with a specific (origin_type, origin_id) pair.
-- Used by quick-create completion to deterministically locate the issue
-- produced by a given agent_task_queue.id — robust against concurrent
-- issue creates by the same agent (assignment task + quick-create both
-- running with max_concurrent_tasks > 1).
SELECT * FROM issue
WHERE workspace_id = $1
  AND origin_type = $2
  AND origin_id = $3
LIMIT 1;

-- name: ChildIssueProgress :many
SELECT parent_issue_id,
       COUNT(*)::bigint AS total,
       COUNT(*) FILTER (WHERE status = ANY(sqlc.arg('terminal_status_keys')::text[]))::bigint AS done
FROM issue
WHERE workspace_id = $1
  AND parent_issue_id IS NOT NULL
  -- MUL-8472: private projects the caller cannot see.
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL OR NOT (COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
GROUP BY parent_issue_id;

-- SearchIssues: moved to handler (dynamic SQL for multi-word search support).

-- name: SetIssueMetadataKey :one
-- Atomically sets a single key in the issue's metadata JSONB. The
-- workspace_id filter is the authorization gate — handler resolves the
-- issue first so this is also the tenant check. A no-op, a missing issue, or
-- a workspace mismatch returns no rows; callers that must distinguish those
-- cases need a separate workspace-scoped read.
UPDATE issue SET
    metadata = jsonb_set(metadata, ARRAY[sqlc.arg('key')::text], sqlc.arg('value')::jsonb),
    revision = revision + 1,
    last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now()),
    updated_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND metadata -> sqlc.arg('key')::text IS DISTINCT FROM sqlc.arg('value')::jsonb
RETURNING id, workspace_id, metadata, revision;

-- name: DeleteIssueMetadataKey :one
-- Atomically removes a single key from the issue's metadata JSONB.
-- Deleting a missing key is a no-op (returns no rows).
UPDATE issue SET
    metadata = metadata - sqlc.arg('key')::text,
    revision = revision + 1,
    last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now()),
    updated_at = now()
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
  AND metadata ? sqlc.arg('key')::text
RETURNING id, workspace_id, metadata, revision;

-- name: MarkIssueFirstExecuted :one
-- Flips first_executed_at from NULL to now() atomically. Returns the row if
-- this was the first time the issue was executed; no rows otherwise. The
-- analytics issue_executed event fires exactly when this returns a row —
-- retries and re-assignments hit the WHERE clause and no-op.
UPDATE issue
SET first_executed_at = now()
WHERE id = $1 AND first_executed_at IS NULL
RETURNING id, workspace_id, creator_type, creator_id, first_executed_at;

-- name: ResolveIssueRequester :one
SELECT t.originator_user_id FROM agent_task_queue t
JOIN agent a ON a.id = t.agent_id
WHERE t.id = sqlc.arg(origin_id)::uuid
  AND a.id = sqlc.arg(creator_id)::uuid
  AND a.workspace_id = sqlc.arg(workspace_id)::uuid
  AND t.originator_user_id IS NOT NULL
  AND t.originator_source = 'direct_human'
  AND (sqlc.arg(origin_type)::text = 'quick_create'
       OR (sqlc.arg(origin_type)::text = 'agent_create' AND t.trigger_evidence_kind = 'chat'));

-- name: LockIssueForAssigneeReassign :one
-- Locks the issue row inside a queued-task reassignment transaction so we check
-- the live assignee (not a stale pre-tx read) before updating ownership.
SELECT * FROM issue
WHERE id = @id::uuid
  AND workspace_id = @workspace_id::uuid
FOR UPDATE;

-- name: UpdateIssueAssigneeToAgent :one
-- Atomically switches an issue's assignee to an agent when a direct-assign
-- queued run is reassigned to another agent. Workspace_id guards tenancy.
UPDATE issue
SET assignee_type = 'agent',
    assignee_id = @agent_id::uuid,
    revision = revision + CASE WHEN assignee_type IS DISTINCT FROM 'agent' OR assignee_id IS DISTINCT FROM @agent_id::uuid THEN 1 ELSE 0 END,
    last_activity_at = GREATEST(COALESCE(last_activity_at, updated_at), now()),
    updated_at = now()
WHERE id = @id::uuid
  AND workspace_id = @workspace_id::uuid
RETURNING *;

-- name: ListIssueAncestors :many
-- Walks upward from an issue along parent_issue_id to find the highest visible
-- ancestor within the same workspace. Every step, the starting issue included,
-- skips hidden projects, so a start the reader cannot see returns no rows.
-- Stops at cycles or max_depth so callers can detect upward depth truncation.
WITH RECURSIVE ancestors AS (
    SELECT i.id, i.workspace_id, i.number, i.title, i.status, i.priority,
           i.assignee_type, i.assignee_id, i.parent_issue_id, i.project_id,
           i.stage, 0::integer AS depth, ARRAY[i.id]::uuid[] AS visited_ids
    FROM issue i
    WHERE i.id = sqlc.arg(issue_id)::uuid
      AND i.workspace_id = sqlc.arg(workspace_id)::uuid
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL
           OR NOT (COALESCE(i.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))

    UNION ALL

    SELECT p.id, p.workspace_id, p.number, p.title, p.status, p.priority,
           p.assignee_type, p.assignee_id, p.parent_issue_id, p.project_id,
           p.stage, a.depth + 1, a.visited_ids || p.id
    FROM issue p
    JOIN ancestors a ON p.id = a.parent_issue_id
    WHERE p.workspace_id = sqlc.arg(workspace_id)::uuid
      AND a.depth < sqlc.arg(max_depth)::int
      AND NOT (p.id = ANY(a.visited_ids))
      AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL
           OR NOT (COALESCE(p.project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
)
SELECT id, workspace_id, number, title, status, priority,
       assignee_type, assignee_id, parent_issue_id, project_id, stage, depth
FROM ancestors
ORDER BY depth DESC;

-- name: ListIssueTreeLevel :many
-- One level of the issue tree walk: the visible children of the given parents
-- within the workspace, in ListChildIssues sibling order (number ASC). The
-- caller passes its remaining node budget + 1 as row_limit, so a wide level
-- reads at most one row past the cap and the walk never descends further.
SELECT id, workspace_id, number, title, status, priority,
       assignee_type, assignee_id, parent_issue_id, project_id, stage
FROM issue
WHERE workspace_id = sqlc.arg(workspace_id)::uuid
  AND parent_issue_id = ANY(sqlc.arg(parent_ids)::uuid[])
  AND (sqlc.narg('hidden_project_ids')::uuid[] IS NULL
       OR NOT (COALESCE(project_id, '00000000-0000-0000-0000-000000000000'::uuid) = ANY(sqlc.narg('hidden_project_ids')::uuid[])))
ORDER BY number ASC
LIMIT sqlc.arg(row_limit)::int;
