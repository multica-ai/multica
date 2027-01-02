-- name: CreateChatSession :one
-- Callers take LockWorkspaceForChatSessionCreate first; the statement takes
-- the same workspace write fence (see LockWorkspaceForDelete) on its own too.
--
-- agent_id has no foreign key to lean on (MUL-11575): the statement takes the
-- FOR KEY SHARE lock on the agent that the key used to take, after the
-- workspace, and writes no row once the agent is gone. An agent delete holds
-- it FOR UPDATE (deleteSystemAgents). runtime_id is only the daemon's resume
-- pointer, compared with a claiming task's runtime, so it takes no lock: a
-- deleted runtime's id matches no task, which reads the same as NULL.
INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, runtime_id, is_agent_intro, project_id, id)
SELECT $1, $2, $3, $4, (SELECT runtime_id FROM agent WHERE id = $2), $5, sqlc.narg('project_id'), COALESCE(sqlc.narg('id')::uuid, gen_random_uuid())
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
  AND EXISTS (SELECT 1 FROM agent WHERE agent.id = $2 FOR KEY SHARE)
RETURNING *;

-- name: CreateProjectMainChatSession :one
INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, runtime_id, is_agent_intro, project_id, is_project_main, explicitly_created_at, id)
SELECT $1, $2, $3, $4, (SELECT runtime_id FROM agent WHERE id = $2), FALSE, $5, TRUE, now(), COALESCE(sqlc.narg('id')::uuid, gen_random_uuid())
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = $1 FOR KEY SHARE)
  AND EXISTS (SELECT 1 FROM agent WHERE agent.id = $2 FOR KEY SHARE)
RETURNING *;

-- name: UpdateChatSessionAgent :one
UPDATE chat_session
SET agent_id = $2,
    runtime_id = sqlc.narg('runtime_id'),
    session_id = sqlc.narg('session_id'),
    work_dir = sqlc.narg('work_dir'),
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: UpsertChatSessionAgentState :exec
INSERT INTO chat_session_agent_state (chat_session_id, agent_id, runtime_id, session_id, work_dir, updated_at)
VALUES ($1, $2, sqlc.narg('runtime_id'), sqlc.narg('session_id'), sqlc.narg('work_dir'), now())
ON CONFLICT (chat_session_id, agent_id)
DO UPDATE SET
    runtime_id = EXCLUDED.runtime_id,
    session_id = EXCLUDED.session_id,
    work_dir = EXCLUDED.work_dir,
    updated_at = now();

-- name: UpsertChatSessionAgentStateCoalesce :exec
INSERT INTO chat_session_agent_state (chat_session_id, agent_id, runtime_id, session_id, work_dir, updated_at)
VALUES ($1, $2, sqlc.narg('runtime_id'), sqlc.narg('session_id'), sqlc.narg('work_dir'), now())
ON CONFLICT (chat_session_id, agent_id)
DO UPDATE SET
    runtime_id = COALESCE(EXCLUDED.runtime_id, chat_session_agent_state.runtime_id),
    session_id = COALESCE(EXCLUDED.session_id, chat_session_agent_state.session_id),
    work_dir   = COALESCE(EXCLUDED.work_dir, chat_session_agent_state.work_dir),
    updated_at = now();

-- name: ClearAllChatSessionAgentStateSessions :exec
UPDATE chat_session_agent_state
SET session_id = NULL,
    runtime_id = NULL,
    updated_at = now()
WHERE chat_session_id = sqlc.arg('chat_session_id');

-- name: UpdateChatSessionRollingSummary :exec
-- Monotonic CAS update so a slower background summary pass can never overwrite
-- a newer cursor or clobber a manual compact pass. Intentionally leaves
-- updated_at untouched so background refreshes do not reorder session lists.
UPDATE chat_session
SET rolling_summary = sqlc.arg('rolling_summary'),
    rolling_summary_cursor_at = sqlc.arg('cursor_at'),
    rolling_summary_cursor_id = sqlc.arg('cursor_id'),
    rolling_summary_updated_at = now()
WHERE id = sqlc.arg('id')
  AND (
    rolling_summary_cursor_at IS NULL
    OR (rolling_summary_cursor_at, rolling_summary_cursor_id) < (sqlc.arg('cursor_at'), sqlc.arg('cursor_id'))
  );

-- name: ForceRotateChatSession :one
-- Atomically clears the active provider session pointer and advances
-- session_rollover_at after the caller has locked chat_session
-- (LockChatSessionForEnqueue) and verified no active tasks exist in a
-- subsequent statement so READ COMMITTED sees concurrent enqueues.
-- Clamps session_rollover_at to at least the newest existing message timestamp
-- so sub-millisecond clock skew never makes an already-rotated message look
-- newer than the rollover cutoff.
UPDATE chat_session cs
SET session_id = NULL,
    runtime_id = NULL,
    session_rollover_at = GREATEST(
      now(),
      COALESCE(
        (SELECT MAX(m.created_at) FROM chat_message m WHERE m.chat_session_id = cs.id),
        '-infinity'::timestamptz
      )
    ),
    updated_at = now()
WHERE cs.id = sqlc.arg('id')
RETURNING cs.*;

-- name: StampChatSessionRolloverAt :exec
-- Advances session_rollover_at after a terminal context_overflow failure so
-- GetLastChatTaskSession cannot jump backward onto an older pre-overflow
-- session.
UPDATE chat_session
SET session_rollover_at = GREATEST(COALESCE(session_rollover_at, '-infinity'::timestamptz), now())
WHERE id = sqlc.arg('id')
  AND agent_id = sqlc.arg('agent_id');

-- name: ListSettledChatMessagesAfterCursor :many
-- Returns settled visible conversation messages strictly after the rolling
-- summary cursor (or from the start when cursor_at is NULL), oldest-first,
-- excluding synthetic context-compaction divider notices.
SELECT m.id, m.role, m.content, m.message_kind, m.created_at
FROM chat_message m
WHERE m.chat_session_id = sqlc.arg('chat_session_id')
  AND m.message_kind IN ('message', 'project_notice')
  AND NOT (m.message_kind = 'project_notice' AND m.content = 'Earlier context organized')
  AND (
    sqlc.narg('cursor_at')::timestamptz IS NULL
    OR (m.created_at, m.id) > (sqlc.narg('cursor_at')::timestamptz, sqlc.narg('cursor_id')::uuid)
  )
  AND (
    m.role <> 'user'
    OR EXISTS (
      SELECT 1
      FROM chat_task_supplement s
      WHERE s.message_id = m.id
        AND s.status = 'delivered'
    )
    OR (
      m.task_id IS NOT NULL
      AND EXISTS (
        SELECT 1
        FROM agent_task_queue done_t
        WHERE done_t.chat_session_id = m.chat_session_id
          AND (done_t.id = m.task_id OR done_t.chat_input_task_id = m.task_id)
          AND done_t.status IN ('completed', 'failed')
      )
      AND NOT EXISTS (
        SELECT 1
        FROM agent_task_queue pending_t
        WHERE pending_t.chat_session_id = m.chat_session_id
          AND (pending_t.id = m.task_id OR pending_t.chat_input_task_id = m.task_id)
          AND pending_t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
      )
    )
  )
ORDER BY m.created_at ASC, m.id ASC
LIMIT sqlc.arg('row_limit');

-- name: GetChatSessionSegmentStats :one
-- Counts settled visible messages and total character volume accumulated since
-- the last rollover cutoff, providing a provider-agnostic fallback signal when
-- a runtime does not report token usage.
SELECT
  COUNT(*)::bigint AS message_count,
  COALESCE(SUM(char_length(m.content)), 0)::bigint AS total_chars
FROM chat_message m
JOIN chat_session cs ON cs.id = m.chat_session_id
WHERE m.chat_session_id = sqlc.arg('chat_session_id')
  AND m.message_kind = 'message'
  AND (cs.session_rollover_at IS NULL OR m.created_at > cs.session_rollover_at)
  AND (
    m.role <> 'user'
    OR (
      m.task_id IS NOT NULL
      AND EXISTS (
        SELECT 1
        FROM agent_task_queue done_t
        WHERE done_t.chat_session_id = m.chat_session_id
          AND (done_t.id = m.task_id OR done_t.chat_input_task_id = m.task_id)
          AND done_t.status IN ('completed', 'failed')
      )
    )
  );

-- name: ListIsolatedCheckinMessagesSinceLastMainTask :many
-- Finds visible assistant updates posted by isolated scheduled Project
-- check-ins AFTER the last completed non-isolated task on this session. When
-- the main Lead resumes its warm provider session, these concise updates are
-- prepended so the warm session never misses an actionable check-in brief.
WITH last_main AS (
  SELECT MAX(q.completed_at) AS at
  FROM agent_task_queue q
  WHERE q.chat_session_id = sqlc.arg('chat_session_id')
    AND q.agent_id = sqlc.arg('agent_id')
    AND q.status = 'completed'
    AND NOT COALESCE((q.context->>'isolated_session')::boolean, FALSE)
), recent_briefs AS (
  SELECT m.id, m.content, m.created_at
  FROM chat_message m
  JOIN agent_task_queue t ON t.id = m.task_id
  WHERE m.chat_session_id = sqlc.arg('chat_session_id')
    AND m.role = 'assistant'
    AND m.message_kind = 'message'
    AND COALESCE((t.context->>'isolated_session')::boolean, FALSE) = TRUE
    AND ((SELECT at FROM last_main) IS NULL OR m.created_at > (SELECT at FROM last_main))
  ORDER BY m.created_at DESC, m.id DESC
  LIMIT 3
)
SELECT id, content, created_at
FROM recent_briefs
ORDER BY created_at ASC, id ASC;

-- name: ClearChatSessionAgentStateIfMatches :exec
UPDATE chat_session_agent_state
SET session_id = NULL,
    runtime_id = NULL,
    updated_at = now()
WHERE chat_session_id = sqlc.arg('chat_session_id')
  AND agent_id = sqlc.arg('agent_id')
  AND session_id = sqlc.arg('session_id')
  AND runtime_id = sqlc.arg('runtime_id');

-- name: GetChatSessionAgentState :one
SELECT * FROM chat_session_agent_state
WHERE chat_session_id = $1 AND agent_id = $2;

-- name: DeleteChatSessionAgentStatesBySession :exec
-- chat_session_agent_state carries no chat_session FK, so DeleteChatSessionRows
-- prunes it inside its transaction alongside chat_draft_restore and chat_wakeup.
DELETE FROM chat_session_agent_state
WHERE chat_session_id = $1;

-- name: HasActiveChatTaskInSession :one
SELECT EXISTS (
    SELECT 1 FROM agent_task_queue
    WHERE chat_session_id = $1
      AND status IN ('dispatched', 'running', 'waiting_local_directory')
)::boolean;

-- name: ListRecentChatMessagesForHandoff :many
-- Only already-settled conversation messages belong in handoff history. A user
-- message whose owning task is still queued/in-flight/deferred (or cancelled
-- without completing) has not been processed yet and must NOT be injected into
-- an earlier turn such as kickoff or a hot-swapped Lead's first reply — unless
-- it is a mid-turn supplement already acknowledged ('delivered') by a prior Lead.
SELECT m.id, m.role, m.content, m.message_kind, m.created_at
FROM chat_message m
WHERE m.chat_session_id = $1
  AND m.message_kind IN ('message', 'project_notice')
  AND (
    m.role <> 'user'
    OR EXISTS (
      SELECT 1
      FROM chat_task_supplement s
      WHERE s.message_id = m.id
        AND s.status = 'delivered'
    )
    OR (
      m.task_id IS NOT NULL
      AND EXISTS (
        SELECT 1
        FROM agent_task_queue done_t
        WHERE done_t.chat_session_id = m.chat_session_id
          AND (done_t.id = m.task_id OR done_t.chat_input_task_id = m.task_id)
          AND done_t.status IN ('completed', 'failed')
      )
      AND NOT EXISTS (
        SELECT 1
        FROM agent_task_queue pending_t
        WHERE pending_t.chat_session_id = m.chat_session_id
          AND (pending_t.id = m.task_id OR pending_t.chat_input_task_id = m.task_id)
          AND pending_t.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
      )
    )
  )
ORDER BY m.created_at DESC, m.id DESC
LIMIT $2;

-- name: ClearChatSessionProjectByProject :exec
-- Project references are intentionally soft (no database FK). Keep chat
-- history while removing the context selection when a project is deleted.
-- Do not touch updated_at: context cleanup is not chat activity.
UPDATE chat_session
SET project_id = NULL
WHERE project_id = $1 AND workspace_id = $2;

-- name: GetChatSession :one
SELECT * FROM chat_session
WHERE id = $1;

-- name: GetChatSessionInWorkspace :one
-- Personal operations, including delete and cancel, never own a project channel.
SELECT * FROM chat_session
WHERE id = $1 AND workspace_id = $2 AND NOT is_project_channel;

-- name: ListChatSessionGCStatuses :many
-- Daemon GC batch lookup. Scoped to the workspace so IDs owned by another
-- workspace read the same as deleted rows.
SELECT id, status, updated_at
FROM chat_session
WHERE workspace_id = sqlc.arg('workspace_id')
  AND id = ANY(sqlc.arg('session_ids')::uuid[]);

-- name: ListChatSessionCreators :many
-- Owners of a page of chat tasks, so task lists can hide the content of chat
-- tasks the viewer did not start.
SELECT id, creator_id, agent_id FROM chat_session
WHERE id = ANY(@ids::uuid[]) AND NOT is_project_channel;

-- name: GetPublicChatSessionInWorkspace :one
-- A channel command is a durable control-plane record, not a public chat turn.
-- Channel-created sessions therefore become public only after they contain a
-- non-command message. Empty first-party sessions stay public so the member can
-- open a newly-created Web Chat and send its first message. The explicit marker
-- is durable, so removing an installation cannot change list visibility.
SELECT cs.* FROM chat_session AS cs
WHERE cs.id = $1
  AND NOT cs.is_project_channel
  AND cs.workspace_id = $2
  AND (
    cs.explicitly_created_at IS NOT NULL
    OR
    EXISTS (
      SELECT 1 FROM chat_message AS public_message
      WHERE public_message.chat_session_id = cs.id
        AND public_message.message_kind != 'channel_command'
    )
  );

-- name: ListChatSessionsByCreator :many
-- IM-style list: each active session with its unread *count* (assistant
-- messages after the read cursor), a preview of the latest message, and
-- ordered by most-recent activity so a new reply bumps a session to the top.
SELECT cs.*,
       (SELECT count(*) FROM chat_message m
          WHERE m.chat_session_id = cs.id
            AND m.role = 'assistant'
            AND m.created_at > cs.last_read_at)::int AS unread_count,
       COALESCE(lm.content, '') AS last_message_content,
       COALESCE(lm.role, '') AS last_message_role,
       lm.created_at AS last_message_at,
       lm.failure_reason AS last_message_failure_reason,
       COALESCE(lm.message_kind, '') AS last_message_kind
FROM chat_session cs
LEFT JOIN LATERAL (
  SELECT content, role, created_at, failure_reason, message_kind
    FROM chat_message m
   WHERE m.chat_session_id = cs.id
     AND m.message_kind != 'channel_command'
   ORDER BY m.created_at DESC
   LIMIT 1
) lm ON true
WHERE cs.workspace_id = $1 AND cs.creator_id = $2 AND cs.status = 'active'
  AND cs.is_project_main = FALSE
  AND NOT cs.is_project_channel
  AND (
    cs.explicitly_created_at IS NOT NULL
    OR
    lm.created_at IS NOT NULL
  )
ORDER BY (cs.pinned_at IS NOT NULL) DESC, cs.pinned_at DESC, COALESCE(lm.created_at, cs.updated_at) DESC;

-- name: ListAllChatSessionsByCreator :many
-- Unlike ListChatSessionsByCreator this returns archived sessions too (for the
-- "Archived" view), so unread_count must stay 0 for archived rows: archiving
-- deliberately does NOT advance last_read_at (so unarchive can restore the true
-- unread state), and live unread badges must never count archived rows (MUL-4360).
-- Expose archived_unread_count separately so the Archived tab's "Unread only"
-- filter can match pre-archive read state without lighting up any live badge.
SELECT cs.*,
       CASE WHEN cs.status = 'archived' THEN 0
            ELSE COALESCE(uc.cnt, 0)
       END::int AS unread_count,
       CASE WHEN cs.status = 'archived' THEN COALESCE(uc.cnt, 0)
            ELSE 0
       END::int AS archived_unread_count,
       COALESCE(lm.content, '') AS last_message_content,
       COALESCE(lm.role, '') AS last_message_role,
       lm.created_at AS last_message_at,
       lm.failure_reason AS last_message_failure_reason,
       COALESCE(lm.message_kind, '') AS last_message_kind
FROM chat_session cs
LEFT JOIN LATERAL (
  SELECT count(*)::int AS cnt FROM chat_message m
   WHERE m.chat_session_id = cs.id
     AND m.role = 'assistant'
     AND m.created_at > cs.last_read_at
) uc ON true
LEFT JOIN LATERAL (
  SELECT content, role, created_at, failure_reason, message_kind
    FROM chat_message m
   WHERE m.chat_session_id = cs.id
     AND m.message_kind != 'channel_command'
   ORDER BY m.created_at DESC
   LIMIT 1
) lm ON true
WHERE cs.workspace_id = $1 AND cs.creator_id = $2
  AND cs.is_project_main = FALSE
  AND NOT cs.is_project_channel
  AND (
    cs.explicitly_created_at IS NOT NULL
    OR
    lm.created_at IS NOT NULL
  )
ORDER BY (cs.pinned_at IS NOT NULL) DESC, cs.pinned_at DESC, COALESCE(lm.created_at, cs.updated_at) DESC;

-- name: ListAgentBuilderSessionsByCreator :many
-- The caller's unfinished agent-creation conversations.
--
-- These never appear in ListChatSessionsByCreator: that list is filtered
-- against ListAllAgents, which is `kind = 'user'` only, so a builder session —
-- whose agent is the hidden `kind = 'system'` carrier — is invisible to every
-- chat surface by construction. This statement is the only way back to one,
-- which is why the studio may stop deleting them on navigation.
--
-- `a.runtime_id` is the whole point of the join. The carrier is what
-- SendDirectChatMessage reads to stamp a chat task's runtime, so it is the only
-- truthful answer to "where does this conversation run". Deliberately NOT
-- cs.runtime_id: that is the daemon's resume pointer, left stale on purpose
-- after a runtime switch (see RebindAgentBuilderRuntime), so resuming from it
-- would put the picker on a runtime that no longer executes anything — the
-- exact split MUL-5163 removed.
--
-- A conversation qualifies once it holds something the user would miss: a
-- message, or a saved configuration. Requiring a message alone was wrong — the
-- form on the right is editable from the moment the session exists and
-- autosaves, so someone can open the builder, type a name, and leave before the
-- first turn. That session has real work in it and was unreachable. Requiring
-- neither is also wrong: a session opened and abandoned untouched is not a
-- draft, and would put an empty row in front of the user on every accidental
-- entry into the flow.
--
-- The stored draft rides along instead of needing its own fetch: the studio
-- renders this list beside the conversation it is switching between, so the
-- configuration for the row the user picks has to be in hand at click time.
-- LEFT JOIN because a conversation that has only ever been driven by the AI has
-- no saved draft — the client replays the last <agent_draft> block in that case.
SELECT cs.id,
       cs.title,
       cs.created_at,
       cs.updated_at,
       a.runtime_id,
       COALESCE(lm.content, '') AS last_message_content,
       COALESCE(lm.role, '') AS last_message_role,
       lm.created_at AS last_message_at,
       d.draft AS stored_draft
FROM chat_session cs
JOIN agent a ON a.id = cs.agent_id
LEFT JOIN agent_builder_draft d ON d.chat_session_id = cs.id
LEFT JOIN LATERAL (
  SELECT content, role, created_at
    FROM chat_message m
   WHERE m.chat_session_id = cs.id
   ORDER BY m.created_at DESC
   LIMIT 1
) lm ON true
WHERE cs.workspace_id = $1
  AND cs.creator_id = $2
  AND cs.status = 'active'
  AND a.kind = 'system'
  AND a.system_key LIKE 'agent_builder:%'
  AND (lm.created_at IS NOT NULL OR d.chat_session_id IS NOT NULL)
-- A draft-only session has no message to sort by; fall back to when its
-- configuration was last written so it still lands in activity order.
ORDER BY COALESCE(lm.created_at, d.updated_at, cs.updated_at) DESC;

-- name: UpdateChatSessionTitle :one
UPDATE chat_session SET title = $2, updated_at = now()
WHERE id = $1
RETURNING *;

-- name: MarkChatSessionExplicitlyCreated :one
UPDATE chat_session
SET explicitly_created_at = COALESCE(explicitly_created_at, now())
WHERE id = $1
RETURNING *;

-- name: InitializeChatSessionTitle :one
UPDATE chat_session AS session
SET title = @title
WHERE session.id = @id
  AND session.title = ''
  AND NOT EXISTS (
    SELECT 1 FROM chat_message AS message
    WHERE message.chat_session_id = session.id
      AND message.role = 'user'
      AND message.message_kind != 'channel_command'
  )
RETURNING *;

-- name: ReplaceImplicitChatSessionTitle :one
-- Hidden channel sessions were not user-visible or manually renameable before
-- their first ordinary turn. Replace the legacy platform-generic title (or the
-- new empty placeholder) under the append transaction's route fence. An empty
-- title deliberately prepares a media-only first turn for attachment naming.
UPDATE chat_session AS session
SET title = @title
WHERE session.id = @id
  AND session.explicitly_created_at IS NULL
  AND NOT EXISTS (
    SELECT 1 FROM chat_message AS message
    WHERE message.chat_session_id = session.id
      AND message.role = 'user'
      AND message.message_kind != 'channel_command'
  )
RETURNING *;

-- name: InitializeChatSessionMediaTitle :one
UPDATE chat_session AS session
SET title = @title
WHERE session.id = @id
  AND session.title = ''
  AND EXISTS (
    SELECT 1 FROM chat_message AS message
    WHERE message.id = @message_id
      AND message.chat_session_id = session.id
      AND message.role = 'user'
      AND message.message_kind != 'channel_command'
  )
  AND NOT EXISTS (
    SELECT 1 FROM chat_message AS other_message
    WHERE other_message.chat_session_id = session.id
      AND other_message.role = 'user'
      AND other_message.message_kind != 'channel_command'
      AND other_message.id != @message_id
  )
RETURNING *;

-- name: UpdateChatSessionProject :one
-- Project context is user-editable session metadata. Do not touch updated_at:
-- changing context is not conversation activity and must not reorder history.
UPDATE chat_session
SET project_id = sqlc.narg('project_id')
WHERE id = sqlc.arg('id') AND workspace_id = sqlc.arg('workspace_id')
RETURNING *;

-- name: UpdateChatSessionTitleIfCurrent :one
-- Compare-and-swap the title: only overwrite it when it still equals the
-- value the caller observed (@expected_title). This is the idempotency /
-- no-clobber guard behind LLM auto-titling (MUL-4295): the async generator
-- captures the session's current (default/original) title before calling the
-- model, and this write lands only if a manual rename or a competing writer
-- has not changed the title in the meantime. A mismatch returns pgx.ErrNoRows
-- (zero rows updated), which the caller treats as "someone renamed it — leave
-- it alone", NOT as an error.
UPDATE chat_session SET title = @new_title, updated_at = now()
WHERE id = @id AND title = @expected_title
RETURNING *;

-- name: SetChatSessionPinned :one
-- Pin/unpin a chat. Deliberately does NOT touch updated_at: pinning is a
-- list-ordering preference, not activity, so it must not bump the session's
-- last-activity sort key (which would make an unpinned chat jump the list).
-- pinned = true stamps pinned_at only when it was NULL, so re-pinning keeps
-- the original pin order; pinned = false clears it.
UPDATE chat_session
SET pinned_at = CASE WHEN @pinned::bool THEN COALESCE(pinned_at, now()) ELSE NULL END
WHERE id = $1
RETURNING *;

-- name: SetChatSessionArchived :one
-- Archive/unarchive a chat session by flipping status between 'active' and
-- 'archived'. Bumps updated_at so the row re-sorts on the receiving list. The
-- send-message path refuses archived sessions (see SendChatMessage), so the
-- conversation is effectively read-only until it is unarchived.
UPDATE chat_session
SET status = CASE WHEN @archived::bool THEN 'archived' ELSE 'active' END,
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: UpdateChatSessionSession :exec
-- Updates the resume pointer for a chat session ONLY when the task's agent still
-- owns the session. Scoping by agent_id prevents a late-finishing task of a
-- swapped-out Project Lead Agent from overwriting the new Lead's resume pointer
-- or working directory (MUL-11612). Empty/NULL inputs are ignored via COALESCE
-- so a task that completes without a session_id cannot wipe out a previously
-- recorded resume pointer.
UPDATE chat_session
SET session_id = COALESCE(sqlc.narg('session_id'), session_id),
    work_dir = COALESCE(sqlc.narg('work_dir'), work_dir),
    runtime_id = COALESCE(sqlc.narg('runtime_id'), runtime_id),
    updated_at = now()
WHERE id = sqlc.arg('id')
  AND agent_id = sqlc.arg('agent_id');

-- name: ClearChatSessionSessionIfMatches :exec
-- Drops the chat session's resume pointer, but only while it still belongs to
-- the task's agent and points at the exact session the caller proved
-- unresumable.
--
-- The claim handler reads chat_session.session_id FIRST and only falls back to
-- GetLastChatTaskSession when it is empty, so a poisoned pointer here bypasses
-- every filter that query applies. Declining to OVERWRITE the pointer on a
-- resume-unsafe failure — which is all the fail path used to do — leaves the
-- dead session in place and the next turn resumes it (GH #6066).
--
-- The agent_id + session_id + runtime_id predicate is what makes this safe to
-- run in the fail transaction: a concurrent turn or Lead Agent swap that has
-- already written a NEW pointer does not match, so its healthy session survives
-- instead of being cleared by a slower sibling's failure. work_dir is
-- deliberately left alone — the directory is still reusable, only the
-- conversation is not.
UPDATE chat_session
SET session_id = NULL,
    runtime_id = NULL,
    updated_at = now()
WHERE id = sqlc.arg('id')
  AND agent_id = sqlc.arg('agent_id')
  AND session_id = sqlc.arg('session_id')
  AND runtime_id = sqlc.arg('runtime_id');

-- name: AdvanceCancelledChatSessionPointer :exec
-- Moves a chat's resume pointer onto the session a CANCELLED task recorded
-- (GH #6340), scoped to the session's current agent so a late cancellation or
-- pin-session from a swapped-out Project Lead Agent never overwrites the new
-- Lead's pointer (MUL-11612).
--
-- Cancellation is the one terminal state that never reports back: the daemon
-- discards its result and only sends a cancel-ack, so neither CompleteTask nor
-- FailTask — the only other writers of chat_session.session_id — ever runs. The
-- claim handler reads this pointer BEFORE falling back to
-- GetLastChatTaskSession, so on a chat that already has history a pointer left
-- on the previous turn shadows the cancelled turn's session no matter what the
-- fallback would have found.
--
-- Two callers, one statement, because both are races the other cannot cover:
-- the cancel path runs it inside the status-flip transaction (so no follow-up
-- can observe `cancelled` while the pointer still names the older session), and
-- the pin path runs it after a mid-flight pin lands on an already-cancelled row
-- (Codex waits for its rollout, so the pin routinely arrives after the cancel —
-- at which point the cancel path saw no session to publish).
--
-- Everything it decides on is read from the task row inside the statement, so
-- neither caller can act on a stale in-memory copy. The NOT EXISTS guard is what
-- makes the late pin safe: a NEWER task of the same agent on this chat that
-- already recorded a session owns the pointer, and a straggler must not drag
-- the conversation backwards onto the turn the user interrupted.
--
-- The newer-task lookup depends on
-- idx_agent_task_queue_chat_session (migration 472). Neither chat_pending_v3
-- nor chat_terminal_resume can replace it: this guard spans both in-flight and
-- terminal tasks and compares created_at; the broader index also serves the
-- chat_session foreign-key delete lookup.
UPDATE chat_session cs
SET session_id = t.session_id,
    runtime_id = t.runtime_id,
    work_dir   = COALESCE(t.work_dir, cs.work_dir),
    updated_at = now()
FROM agent_task_queue t
WHERE t.id = sqlc.arg('task_id')
  AND t.chat_session_id = cs.id
  AND cs.agent_id = t.agent_id
  AND t.status = 'cancelled'
  AND t.session_id IS NOT NULL
  AND t.runtime_id IS NOT NULL
  AND NOT COALESCE((t.context->>'isolated_session')::boolean, FALSE)
  AND (cs.session_rollover_at IS NULL OR t.created_at > cs.session_rollover_at)
  AND NOT EXISTS (
      SELECT 1 FROM agent_task_queue newer
      WHERE newer.chat_session_id = t.chat_session_id
        AND newer.agent_id = t.agent_id
        AND newer.id <> t.id
        AND newer.session_id IS NOT NULL
        AND newer.created_at > t.created_at
  );

-- name: AdvanceCancelledChatSessionAgentState :exec
-- Records a cancelled task's resume pointer strictly under its own
-- (chat_session_id, agent_id) slot so a swapped-out Project Lead Agent keeps
-- its own resume state without touching chat_session for the active Lead.
INSERT INTO chat_session_agent_state (chat_session_id, agent_id, runtime_id, session_id, work_dir, updated_at)
SELECT t.chat_session_id, t.agent_id, t.runtime_id, t.session_id, t.work_dir, now()
FROM agent_task_queue t
WHERE t.id = sqlc.arg('task_id')
  AND t.chat_session_id IS NOT NULL
  AND t.status = 'cancelled'
  AND t.session_id IS NOT NULL
  AND t.runtime_id IS NOT NULL
  AND NOT COALESCE((t.context->>'isolated_session')::boolean, FALSE)
  AND NOT EXISTS (
      SELECT 1 FROM agent_task_queue newer
      WHERE newer.chat_session_id = t.chat_session_id
        AND newer.agent_id = t.agent_id
        AND newer.id <> t.id
        AND newer.session_id IS NOT NULL
        AND newer.created_at > t.created_at
  )
ON CONFLICT (chat_session_id, agent_id)
DO UPDATE SET
    runtime_id = EXCLUDED.runtime_id,
    session_id = EXCLUDED.session_id,
    work_dir   = COALESCE(EXCLUDED.work_dir, chat_session_agent_state.work_dir),
    updated_at = now();

-- name: LockChatSessionForDelete :one
-- Acquires an exclusive (FOR UPDATE) row lock on chat_session(id). Used by
-- the delete path so that a concurrent SendChatMessage cannot enqueue a new
-- agent_task_queue row referencing this session between our cancel and
-- delete steps. Every statement that writes a row naming the session
-- (CreateChatMessage, CreateChatTask, CreateAttachment,
-- LinkAttachmentsToChatMessage) takes FOR KEY SHARE on it, which conflicts
-- with FOR UPDATE: a concurrent write blocks here and then writes no row once
-- the delete commits (MUL-11572; the foreign keys used to do this).
SELECT id FROM chat_session
WHERE id = $1
FOR UPDATE;

-- name: LockChatSessionForAppend :one
-- The append transaction's first lock. FOR KEY SHARE remains compatible with
-- task enqueue's FOR NO KEY UPDATE while establishing chat_session -> binding
-- -> generation order before the later TouchChatSession update.
SELECT id FROM chat_session
WHERE id = $1
FOR KEY SHARE;

-- name: LockChatSessionForRuntimeBind :one
-- Acquires an exclusive (FOR UPDATE) row lock on chat_session(id), serialising
-- "which runtime does this session execute on" against "enqueue the next task".
--
-- Both SendDirectChatMessage and the agent-builder runtime switch take this lock
-- for their whole transaction. Without it the two are a read-then-write race: a
-- send reads the carrier agent's runtime_id, the switch then passes its
-- pending-task check and rebinds the carrier, and the send finally inserts a task
-- still stamped with the pre-switch runtime — so the user is told the switch
-- succeeded while their message runs on the old runtime (MUL-5163).
--
-- The lock alone is not sufficient: the send path must also re-read the agent
-- INSIDE the locked transaction, because a send blocked at INSERT would otherwise
-- resume and write the runtime_id it read before blocking.
--
-- Same row and same lock mode as LockChatSessionForDelete, and both take it as
-- their first statement, so the delete path and this one cannot deadlock.
SELECT id FROM chat_session
WHERE id = $1
FOR UPDATE;

-- name: LockChatSessionForEnqueue :one
-- The chat-task enqueue's answer to archiving, and the one lock on this row
-- that a concurrent inbound message must NOT wait behind.
--
-- The channel run trigger is debounced, so the message is persisted the moment
-- it arrives and the task row is created a window later. An archive committing
-- inside that window cancels the tasks it can see — there are none yet — and
-- deletes the channel binding, and the flush then enqueues onto a conversation
-- the user closed. ClaimAgentTask does not read chat_session.status, so the
-- daemon runs it. Taking this lock as the enqueue transaction's first
-- statement and re-reading status under it makes both interleavings safe:
-- enqueue-then-archive is caught by the archive's cancel, archive-then-enqueue
-- is refused here.
--
-- FOR NO KEY UPDATE, not the FOR UPDATE the delete / runtime-bind / draft locks
-- take, and the difference is the point. Those three want to block concurrent
-- INSERTs that reference this row: FOR UPDATE conflicts with the FOR KEY SHARE
-- an FK insert takes on its parent, which is exactly how LockChatSessionForDelete
-- stops a send from slipping a task in between its cancel and its delete. This
-- lock wants the opposite. Every inbound channel message is an INSERT into
-- chat_message, FK'd to this same row, and the flush it eventually triggers
-- holds this lock for the whole enqueue — under FOR UPDATE the room's next
-- message would block behind the previous message's enqueue. FOR NO KEY UPDATE
-- does not conflict with FOR KEY SHARE, so appends keep flowing, while it still
-- conflicts with FOR UPDATE and with FOR NO KEY UPDATE — which is what
-- SetChatSessionArchived's UPDATE (status is not a key column) and the delete
-- path's lock take. So the archive and the delete still serialise against this
-- enqueue in both directions, which is all this guard needs.
--
-- Returns the whole row, not just the id, for the same reason
-- LockChatSessionForDraftWrite does: the caller must re-check status INSIDE the
-- transaction, because an enqueue blocked here resumes holding the row it read
-- before blocking — and the archive is what it was blocked on.
--
-- Same row and same position (first statement) as the other three, so the
-- repo-wide chat_session -> agent_task_queue order is unchanged and no new
-- deadlock edge is introduced.
SELECT * FROM chat_session
WHERE id = $1
FOR NO KEY UPDATE;

-- name: LockChatSessionForDraftWrite :one
-- The autosave half of the agent_builder_draft protocol, and the writer's
-- answer to LockChatSessionForDelete.
--
-- agent_builder_draft carries no chat_session FK (repo rule), so an INSERT into
-- it takes no lock on the parent row and nothing stops a draft from landing
-- after its conversation is gone: the save path read the session, the delete
-- transaction then committed, and the upsert still succeeded — leaving a row
-- the user explicitly discarded, invisible to the UI and unreachable by every
-- prune except the workspace teardown. The FK that would have rejected that
-- INSERT is the one we are not allowed to have, so the lock replaces it.
--
-- Returns the whole row, not just the id: the caller must re-check creator and
-- status INSIDE the transaction, because a save blocked here resumes holding
-- values it read before blocking (the same reason the runtime-bind path re-reads
-- the agent under its lock).
--
-- Same row and same lock mode as LockChatSessionForDelete and
-- LockChatSessionForRuntimeBind, taken as the transaction's first statement, so
-- no ordering against the repo-wide chat_session -> agent_task_queue sequence is
-- introduced and none of the three can deadlock against each other.
SELECT * FROM chat_session
WHERE id = $1
FOR UPDATE;

-- name: ListChatSessionsByAgents :many
-- The chat sessions of agents that are being deleted (deleteSystemAgents).
-- chat_session.agent_id was ON DELETE CASCADE (MUL-11575); each session now
-- goes through the chat session delete instead. Uses idx_chat_session_agent_id.
SELECT * FROM chat_session
WHERE agent_id = ANY(@agent_ids::uuid[])
ORDER BY id;

-- name: DeleteChatSession :exec
-- Hard delete. Callers MUST run inside the same transaction that holds
-- LockChatSessionForDelete, that has already cancelled any in-flight tasks
-- (see CancelAgentTasksByChatSession) so the daemon does not keep running work
-- whose result has nowhere to land, and that has removed everything keyed by
-- the session: DeleteChatSessionAttachments, DeleteChatMessagesBySession,
-- DetachTasksFromChatSession and DeleteLegacyLarkChatSessionRows replace the
-- legacy foreign keys' delete actions (MUL-11572). workspace_id in the WHERE
-- clause is a SQL-layer tenant guard; see DeleteIssue.
DELETE FROM chat_session WHERE id = $1 AND workspace_id = $2;

-- name: LockChatMessagesBySession :many
-- The ids DeleteChatSessionAttachments needs, locked first. The lock waits for
-- a writer that locked a message to bind a file, so the attachment delete
-- that follows sees what that writer committed.
SELECT id FROM chat_message WHERE chat_session_id = $1
FOR UPDATE;

-- name: DeleteChatMessagesBySession :exec
-- Replaces the ON DELETE CASCADE of chat_message.chat_session_id.
DELETE FROM chat_message WHERE chat_session_id = $1;

-- name: DeleteChatSessionAttachments :many
-- Replaces the ON DELETE CASCADE of attachment.chat_session_id and, for the
-- session's messages, of attachment.chat_message_id. An agent's reply files
-- are bound to their message without the session, hence both. Returns the
-- storage URLs for cleanup after commit. Two equality lookups, each on its own
-- partial index.
DELETE FROM attachment
WHERE chat_session_id = sqlc.arg(chat_session_id)
   OR chat_message_id = ANY(sqlc.arg(chat_message_ids)::uuid[])
RETURNING url;

-- name: DetachTasksFromChatSession :exec
-- Replaces the ON DELETE SET NULL of agent_task_queue.chat_session_id: the
-- session's runs outlive it as history. The delete path has already locked
-- every one of these rows (CancelAgentTasksByChatSession,
-- PurgeChatSessionTaskContent).
UPDATE agent_task_queue SET chat_session_id = NULL
WHERE chat_session_id = $1;

-- name: DeleteLegacyLarkChatSessionRows :exec
-- Replaces the ON DELETE CASCADE of the two lark_* tables that still name a
-- session. Nothing has written them since migration 124 moved the data to
-- the channel_* tables, so no write can race this; they only hold rows from
-- before it.
WITH deleted_bindings AS (
    DELETE FROM lark_chat_session_binding AS b WHERE b.chat_session_id = $1
)
DELETE FROM lark_outbound_card_message AS m WHERE m.chat_session_id = $1;

-- name: TouchChatSession :exec
UPDATE chat_session SET updated_at = now()
WHERE id = $1;

-- name: CreateChatMessage :one
-- message_kind and quick_actions default via COALESCE so every existing caller
-- (which omits it) keeps writing ordinary messages; the empty-reply path passes
-- 'no_response' to mark a visible turn with no text output (MUL-4351).
--
-- chat_session_id has no foreign key to lean on (MUL-11572), so the statement
-- takes the FOR KEY SHARE lock on the session that the key used to take. A
-- write racing the session's delete waits for it and then writes no row
-- (pgx.ErrNoRows, where the key raised 23503).
INSERT INTO chat_message (
    chat_session_id, role, content, task_id, failure_reason, elapsed_ms,
    message_kind, quick_actions, channel_media_pending_until, channel_ingested,
    channel_context_revision, id, wakeup_id, quoted_message_id
)
SELECT
    $1, $2, $3, sqlc.narg(task_id), sqlc.narg(failure_reason), sqlc.narg(elapsed_ms),
    COALESCE(sqlc.narg(message_kind)::text, 'message'),
    COALESCE(sqlc.narg(quick_actions)::jsonb, '[]'::jsonb),
    -- The media deadline is DB-clock time: every consumer compares it against
    -- SQL now() (GetChannelMediaPendingUntil, the deferred promote, the
    -- trailing-message guard), so the writer must use the same clock. The
    -- caller passes a relative budget in seconds; an application-clock
    -- timestamp here would let a skewed app node shrink or stretch the
    -- fallback window.
    CASE WHEN sqlc.narg(channel_media_pending_secs)::float8 IS NULL THEN NULL
         ELSE now() + make_interval(secs => sqlc.narg(channel_media_pending_secs)::float8) END,
    COALESCE(sqlc.narg(channel_ingested)::boolean, FALSE),
    sqlc.narg(channel_context_revision),
    COALESCE(sqlc.narg('id')::uuid, gen_random_uuid()),
    sqlc.narg(wakeup_id)::uuid,
    sqlc.narg(quoted_message_id)::uuid
WHERE EXISTS (SELECT 1 FROM chat_session WHERE chat_session.id = $1 FOR KEY SHARE)
RETURNING *;

-- name: TaskHasChannelIngestedMessages :one
-- Immutable channel provenance for a task's user-message input batch:
-- channel_ingested is stamped inside the channel append transaction and never
-- mutated afterwards, so it survives session archiving and installation
-- rebinds that delete the channel_chat_session_binding row. Callers pass the
-- batch OWNER id (chat_input_task_id, which auto-retry clones inherit), not
-- necessarily the task's own id. The cancel restore-delete and the
-- empty-completion silent-drop both gate on this — a channel sender has no
-- Multica composer for a restored draft, and the no_response fallback body
-- must never be pushed to an external channel.
SELECT EXISTS (
    SELECT 1 FROM chat_message
    WHERE task_id = $1
      AND role = 'user'
      AND channel_ingested
) AS channel_ingested;

-- name: GetTaskChannelOrigin :one
-- The whole origin question for one completed task in one round trip: is the
-- task row still there, and did its input arrive over a channel?
--
-- This answers exactly what engine.TaskInputIsChannelIngested answers, in one
-- read instead of two (GetAgentTask, then TaskHasChannelIngestedMessages). That
-- function is the definition; this is a transcription of it, not an improvement
-- on it. Both halves are load-bearing:
--
--   * A task with NO input batch owner is channel-ingested. Migration 158 left
--     both legacy direct rows and channel tasks NULL here, so the owner cannot
--     say which one a row was, and the adapters that read this deliver by
--     default — the behaviour #5645 shipped. Keying the EXISTS on the task's
--     own id instead (COALESCE(chat_input_task_id, id)) silently stops
--     delivering the auto-retry of a legacy channel task: CreateRetryTask
--     copies a NULL owner verbatim, on purpose (see agent.sql), and the clone
--     owns no messages — so it reads as web UI while CopyChannelTaskDelivery
--     has already given it the room's route.
--   * Otherwise the verdict is the batch OWNER'S, not the task's. An auto-retry
--     clone inherits its parent's chat_input_task_id while the user's message
--     stays tagged with the parent, so reading the owner is what lets the clone
--     reach the verdict its parent already has (MUL-4351).
--
-- NO ROW means the task is gone — cancelled and reaped while its ending was in
-- flight. Callers receive pgx.ErrNoRows and must not fold that into "asked in
-- the web UI": it is the absence of a verdict, not a negative one, and the two
-- are recorded differently.
--
-- One round trip rather than two because this read is SYNCHRONOUS ON THE
-- COMPLETION RESPONSE. It runs inside events.Bus.Publish
-- (internal/events/bus.go:61-76), below TaskService.broadcastChatDone
-- (internal/service/task.go:7330) and CompleteTaskWithTransition
-- (internal/service/task.go:4518), which the daemon's POST /tasks/{id}/complete
-- waits for before it answers (internal/handler/daemon.go:4269).
--
-- batch_owner_unknown IS THE SAME FACT, REPORTED SEPARATELY, and it exists for
-- one reader: the log level on a turn that has no delivery row.
--
-- channel_ingested above says "deliver this", and for a NULL owner it says so
-- without evidence — which is right, because delivering is the safe side and
-- the auto-retry of a legacy channel turn depends on it. Warning is the other
-- direction: a missing route is worth paging an operator about only when
-- something actually established the turn was a channel's. A NULL owner
-- establishes nothing, so a missing route on one of those is not evidence of a
-- lost reply; migration 158 left legacy web rows and channel rows alike NULL
-- here, and reading it as "channel" would put the loudest line this adapter has
-- on a pre-158 web turn that auto-retried.
--
-- So one verdict, two readings: deliver on the open side, warn on the closed
-- one. The query reports both and chooses neither.
--
-- Plan: agent_task_queue_pkey for the row, idx_chat_message_input_owner for the
-- EXISTS. Neither side scans.
SELECT (
    task.chat_input_task_id IS NULL
    OR EXISTS (
        SELECT 1
        FROM chat_message
        WHERE task_id = task.chat_input_task_id
          AND role = 'user'
          AND channel_ingested
    )
)::boolean AS channel_ingested,
    (task.chat_input_task_id IS NULL)::boolean AS batch_owner_unknown
FROM agent_task_queue AS task
WHERE task.id = $1;

-- name: SetChatMessageChannelOutboundProvenanceByTask :execrows
-- The assistant row is committed before EventChatDone is published. Attach the
-- external identifiers produced by the adapter to that durable turn so a live
-- provider-history reader can apply the same context-generation boundary as
-- the stored transcript. A send that succeeds but cannot record provenance is
-- deliberately treated as unknown (and therefore excluded from generation >1).
UPDATE chat_message
SET channel_outbound_type = @channel_type,
    channel_outbound_installation_id = @installation_id,
    channel_outbound_chat_id = @channel_chat_id,
    channel_outbound_message_ids = @message_ids::text[]
WHERE task_id = @task_id
  AND role = 'assistant';

-- name: ListChannelOutboundMessageIDsForContext :many
-- Assistant generation is inherited from its owning task, matching
-- ListChatMessagesPageForChannelContext. Provider IDs are scoped by session,
-- adapter, and immutable generation before being trusted as agent context.
SELECT external.message_id::text
FROM chat_message AS message
JOIN agent_task_queue AS owner ON owner.id = message.task_id
CROSS JOIN LATERAL unnest(message.channel_outbound_message_ids) AS external(message_id)
WHERE message.chat_session_id = @chat_session_id
  AND message.role = 'assistant'
  AND message.channel_outbound_type = @channel_type
  AND message.channel_outbound_installation_id = @installation_id
  AND message.channel_outbound_chat_id = @channel_chat_id
  AND message.channel_outbound_message_ids IS NOT NULL
  AND external.message_id = ANY(@candidate_message_ids::text[])
  AND (
      owner.channel_context_revision = @channel_context_revision
      OR (@channel_context_revision = 1 AND owner.channel_context_revision IS NULL)
  );

-- name: GetChannelMediaPendingUntil :one
-- The latest unexpired media deadline gates a channel task. Using a durable
-- task fire_at means a process restart still produces the placeholder fallback.
-- Only a turn that can join a task's input batch may gate one: channel_command
-- turns are excluded from the seal below, so an unrelated later message would
-- otherwise wait out a command's media (or its whole fallback budget, since a
-- command whose create failed never runs the binder that clears the marker).
SELECT channel_media_pending_until
FROM chat_message
WHERE chat_session_id = $1
  AND role = 'user'
  AND message_kind != 'channel_command'
  AND (
      sqlc.narg('channel_context_revision')::bigint IS NULL
      OR channel_context_revision = sqlc.narg('channel_context_revision')::bigint
      OR (
          sqlc.narg('channel_context_revision')::bigint = 1
          AND channel_context_revision IS NULL
      )
  )
  AND channel_media_pending_until > now()
ORDER BY channel_media_pending_until DESC
LIMIT 1;

-- name: ClearChatMessageChannelMediaPending :exec
UPDATE chat_message
SET channel_media_pending_until = NULL
WHERE id = $1 AND chat_session_id = $2;

-- name: UpdateChatMessageContentForChannelMedia :execrows
-- Channel messages are immutable user turns. Media resolution may finish after
-- the initial append, so materialize stable inline attachment references in the
-- same transaction that binds those attachments. The provenance and role guards
-- prevent this narrow post-append path from rewriting ordinary web/agent rows.
UPDATE chat_message
SET content = sqlc.arg(content)
WHERE id = sqlc.arg(id)
  AND chat_session_id = sqlc.arg(chat_session_id)
  AND role = 'user'
  AND channel_ingested;

-- name: LinkUnownedChannelChatMessagesToTask :exec
-- Seals the trailing channel-message batch to its task. The task row and these
-- links are committed together, so an older in-flight task cannot absorb a
-- newer media message and a later assistant row cannot hide that message.
-- channel_command turns were already handled synchronously by Router. They stay
-- durable for channel orchestration but remain unowned and absent from public
-- Chat projections, preventing both immediate and delayed re-execution.
--
-- The boundary is "already answered", not "something newer exists". A reply can
-- only be a reply TO this message if the turn that wrote it started AFTER the
-- message arrived; a turn already running when the message landed had sealed
-- its own input batch before the message existed, so its reply — however late
-- it lands — answers an earlier batch and must not become a boundary. Without
-- that qualifier, a predecessor completing inside the debounce window (message
-- at 18:31:17.7, predecessor reply at 18:31:20.2, seal at 18:31:20.7) sealed
-- ZERO rows: the new task owned an empty input batch and the claim path
-- cancelled it, losing the user's message with no reply (GH #6591).
--
-- The reply's turn is compared through COALESCE(chat_input_task_id, id): an
-- auto-retry clone gets a fresh id while inheriting the root's batch, and it is
-- the ROOT's creation time that says which messages that batch could contain.
-- A non-user row with no task (or whose task row is gone) still counts as a
-- boundary — unattributable output is treated as possibly answering, so the
-- pre-ownership rows of a legacy session are never swept into a new batch.
UPDATE chat_message AS message
SET task_id = @task_id
FROM agent_task_queue AS task
WHERE message.chat_session_id = @chat_session_id
  AND task.id = @task_id
  AND message.role = 'user'
  AND message.task_id IS NULL
  AND message.message_kind != 'channel_command'
  AND (
      task.channel_context_revision IS NULL
      OR message.channel_context_revision = task.channel_context_revision
      OR (
          task.channel_context_revision = 1
          AND message.channel_context_revision IS NULL
      )
  )
  AND NOT EXISTS (
      SELECT 1
      FROM chat_message AS prior
      LEFT JOIN agent_task_queue AS prior_turn
        ON prior_turn.id = prior.task_id
      LEFT JOIN agent_task_queue AS prior_batch
        ON prior_batch.id = COALESCE(prior_turn.chat_input_task_id, prior_turn.id)
      WHERE prior.chat_session_id = @chat_session_id
        AND prior.role != 'user'
        AND (prior.created_at, prior.id) > (message.created_at, message.id)
        AND (prior_batch.id IS NULL OR prior_batch.created_at > message.created_at)
  );

-- name: ListUnownedChannelChatContextRevisions :many
-- Returns every durable context generation that still has channel input without
-- a task owner. A process crash drops in-memory debounce timers; the next normal
-- inbound message uses this list to re-arm older generations instead of only
-- recovering the current one. Legacy NULL revisions are generation 1.
WITH pending AS (
    SELECT DISTINCT COALESCE(channel_context_revision, 1)::bigint AS context_revision
    FROM chat_message
    WHERE chat_session_id = $1
      AND role = 'user'
      AND task_id IS NULL
      AND message_kind != 'channel_command'
)
SELECT pending.context_revision, generation.initiator_user_id
FROM pending
LEFT JOIN channel_chat_context_generation AS generation
  ON generation.chat_session_id = $1
 AND generation.revision = pending.context_revision
ORDER BY pending.context_revision;

-- name: DeferChatTaskForSealedPendingMedia :one
-- Closes the enqueue-vs-append race: under READ COMMITTED a media message can
-- commit between GetChannelMediaPendingUntil and the batch seal above, landing
-- an unexpired media marker inside a task the deadline read decided was
-- 'queued'. Re-derive the deferral from the sealed batch itself, in the same
-- transaction, so a task is never claimable while its own input still has an
-- unexpired marker. No row (ErrNoRows) means no correction was needed.
UPDATE agent_task_queue AS task
SET status = 'deferred', fire_at = pending.max_until
FROM (
    SELECT max(message.channel_media_pending_until) AS max_until
    FROM chat_message AS message
    WHERE message.task_id = @task_id
      AND message.role = 'user'
      AND message.channel_media_pending_until > now()
) AS pending
WHERE task.id = @task_id
  AND pending.max_until IS NOT NULL
  AND (task.fire_at IS NULL OR task.fire_at < pending.max_until)
RETURNING task.*;

-- name: LockUserChatInputByTask :many
-- Locks the MEMBER-TYPED input of a cancelled/edited turn for the caller to
-- delete with DeleteChatMessagesByID. Locking first lets the caller delete the
-- input's files before the rows (MUL-11572): the lock waits for a writer
-- binding a file to it, so the file delete sees what that writer committed.
--
-- The kickoff exclusion is load-bearing since MUL-5827: an onboarding session's
-- first real turn owns two user rows — the member's message and the adopted
-- kickoff — so an unqualified delete would take the kickoff with it. That row
-- is the only copy of the onboarding context and of "you have already greeted
-- them", so losing it makes Mika introduce herself a second time, and the
-- restored row would be an arbitrary one of the two: cancel could hand the
-- member the product's internal prompt as their restored draft, and silently
-- drop what they actually typed. Callers release the kickoff separately
-- (ReleaseOnboardingKickoffFromTask) so the next send re-adopts it.
SELECT message.* FROM chat_message AS message
WHERE message.task_id = $1
  AND message.role = 'user'
  AND message.message_kind <> 'onboarding_kickoff'
  AND message.message_kind <> 'project_kickoff'
  AND message.message_kind <> 'project_checkin'
  -- A wakeup turn's input is the platform's, never a draft to restore.
  AND message.message_kind <> 'wakeup'
  -- Guidance already accepted into a run is conversation history, not the
  -- original draft restored by Stop. Requeued guidance and undelivered
  -- guidance retained onto a retry batch ('withdrawn') remain restorable
  -- alongside the turn's root input.
  AND NOT EXISTS (
      SELECT 1 FROM chat_task_supplement s
      WHERE s.message_id = message.id AND s.status NOT IN ('requeued', 'withdrawn')
  )
ORDER BY message.created_at ASC, message.id ASC
FOR UPDATE OF message;

-- name: DeleteChatMessagesByID :exec
DELETE FROM chat_message WHERE id = ANY(@ids::uuid[]);

-- name: ReleaseOnboardingKickoffFromTask :exec
-- Hands an adopted kickoff on to the session's next un-started turn when its
-- own turn dies (terminal failure, cancel, edit), falling back to unowned when
-- there is no such turn.
--
-- Handing off rather than simply clearing to NULL is what closes the queued
-- successor case. Adoption happens inside a send's transaction, so a message
-- queued WHILE the kickoff's turn was still running found nothing to adopt and
-- never gets another chance: clearing to NULL would leave that already-sealed
-- turn to execute with no onboarding skill, no profile block, and no record
-- that Mika had already greeted the member — exactly the double-introduction
-- this design exists to prevent — while a later message could pick the kickoff
-- up instead, delivering the context to the wrong turn.
--
-- Target restrictions, each load-bearing:
--   * status = 'queued' only. A dispatched/running turn has already had its
--     prompt built from its input batch, so joining it now would consume the
--     kickoff without ever delivering it.
--   * chat_input_task_id = id selects roots that own their own input batch. A
--     retry child names its root instead, and the kickoff is already reachable
--     through that root, so a retry must not be re-targeted.
--   * regenerate_quick_actions_for IS NULL skips background suggestion passes,
--     which carry no user input and are invisible in the transcript.
--
-- Ordering matches the shared visible-head selector above ListChatMessages, so
-- the kickoff lands on whichever turn the member will actually see run next.
UPDATE chat_message
SET task_id = (
    SELECT successor.id
    FROM agent_task_queue AS successor
    WHERE successor.chat_session_id = chat_message.chat_session_id
      AND successor.status = 'queued'
      AND successor.chat_input_task_id = successor.id
      AND successor.regenerate_quick_actions_for IS NULL
      AND successor.id <> $1
    ORDER BY successor.priority DESC, successor.created_at ASC, successor.id ASC
    LIMIT 1
)
WHERE task_id = $1
  AND role = 'user'
  AND message_kind = 'onboarding_kickoff';

-- name: ListChatMessages :many
-- IMPORTANT: the visible-head selector below is also used by
-- ListChatMessagesForLegacyTask, ListChatMessagesPage,
-- ReanchorClaimedDirectChatInput, ReanchorNextQueuedDirectChatInput,
-- ListPendingChatTasksForSession, and CancelQueuedAgentTasksForSession in
-- agent.sql, and ClaimAgentTask and ListClaimCandidateAgents hold a chat's queued
-- rows to it. Keep the eligible statuses and ordering identical: a claimed task
-- is current, a deferred retry precedes still-queued work, and queued peers use
-- claim priority/FIFO order. Background quick-action regeneration is invisible.
-- This is a presentation/visibility order, not a scheduling guarantee:
-- deferred rows are not claimable before promotion, so a queued row may be
-- claimed during the backoff and then becomes the visible claimed head.
-- The filter that hides queued follow-ups collects this session's hidden task
-- ids once, as an array. Written as EXISTS under NOT, PostgreSQL may instead
-- hash every queued task in the table on each read (MUL-12314). COALESCE keeps
-- user messages without a task visible.
SELECT message.* FROM chat_message AS message
WHERE message.chat_session_id = $1
  AND message.message_kind != 'channel_command'
  AND NOT (
    message.role = 'user'
    AND COALESCE(message.task_id = ANY (ARRAY(
      SELECT task.id
      FROM agent_task_queue AS task
      WHERE task.chat_session_id = $1
        AND task.status = 'queued'
        -- "Queued follow-up" is positional, not the row's transient status:
        -- the first pending task is the current turn even before claim.
        AND task.id <> (
          SELECT head.id
          FROM agent_task_queue AS head
          WHERE head.chat_session_id = $1
            AND head.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
            AND head.context->>'two_factor_hold' IS NULL
            AND head.regenerate_quick_actions_for IS NULL
          ORDER BY
            CASE
              WHEN head.status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
              WHEN head.status = 'deferred' THEN 1
              ELSE 2
            END,
            head.priority DESC,
            head.created_at ASC,
            head.id ASC
          LIMIT 1
        )
    )), FALSE)
  )
ORDER BY message.created_at ASC, message.id ASC;

-- name: ListChatMessagesForLegacyTask :many
-- Legacy/reclaimed daemon tasks use trailing history, but must not absorb a
-- newer queued successor that is already bound to its own user message.
SELECT message.* FROM chat_message AS message
WHERE message.chat_session_id = $1
  AND NOT (
    message.role = 'user'
    AND COALESCE(message.task_id = ANY (ARRAY(
      SELECT task.id
      FROM agent_task_queue AS task
      WHERE task.chat_session_id = $1
        AND task.status = 'queued'
        AND task.id <> (
          SELECT head.id
          FROM agent_task_queue AS head
          WHERE head.chat_session_id = $1
            AND head.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
            AND head.context->>'two_factor_hold' IS NULL
            AND head.regenerate_quick_actions_for IS NULL
          ORDER BY
            CASE
              WHEN head.status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
              WHEN head.status = 'deferred' THEN 1
              ELSE 2
            END,
            head.priority DESC,
            head.created_at ASC,
            head.id ASC
          LIMIT 1
        )
    )), FALSE)
  )
ORDER BY message.created_at ASC, message.id ASC;

-- name: ListChatInputMessages :many
-- Loads the immutable user-message input batch owned by a direct-chat task.
-- The caller passes the task's chat_input_task_id (itself for an original send,
-- the root task for an auto-retry child), so a claim reads exactly the messages
-- the user sent for this turn — and never absorbs a message that arrived after
-- the batch was sealed, no matter what the assistant wrote or when. Only used
-- for new task-owned direct-chat tasks; legacy/channel (chat_input_task_id
-- NULL) tasks keep using ListChatMessagesForLegacyTask + trailingUserMessages.
SELECT * FROM chat_message
WHERE task_id = $1 AND role = 'user'
ORDER BY created_at ASC, id ASC;

-- name: ListChatMessagesPageForChannelContext :many
-- Agent-only transcript projection. UI readers continue using the unfiltered
-- ListChatMessagesPage query, while a channel task can see only the context
-- generation snapshotted on that task. Assistant rows inherit their generation
-- from their owning task, so retries and late completions stay in their turn.
SELECT message.*
FROM chat_message AS message
LEFT JOIN agent_task_queue AS owner ON owner.id = message.task_id
WHERE message.chat_session_id = @chat_session_id
  AND message.message_kind != 'channel_command'
  AND (
      (
          message.role = 'user'
          AND (
              message.channel_context_revision = @channel_context_revision
              OR (@channel_context_revision = 1 AND message.channel_context_revision IS NULL)
          )
      )
      OR
      (
          message.role != 'user'
          AND (
              owner.channel_context_revision = @channel_context_revision
              OR (@channel_context_revision = 1 AND owner.channel_context_revision IS NULL)
          )
      )
  )
  -- An open upper bound keeps the cursor in the index condition even
  -- when PostgreSQL reuses a generic plan across pages.
  AND (message.created_at, message.id) < (
    COALESCE(sqlc.narg('before_created_at')::timestamptz, 'infinity'::timestamptz),
    sqlc.narg('before_id')::uuid
  )
ORDER BY message.created_at DESC, message.id DESC
LIMIT @page_limit;

-- name: ReanchorClaimedDirectChatInput :exec
-- An idle direct send is visible while it is the positional queue head. A
-- older/pre-deploy follow-up whose enqueue timestamp puts it before a newer
-- settled reply can still reach claim; this is the fallback that moves only
-- that out-of-order user row to the new turn boundary. In-order visible heads
-- keep their original timestamp, so an idle send already returned to a cursor
-- client never moves merely because a daemon claimed it.
--
-- The task's own created_at remains immutable and continues to drive queue
-- FIFO, wait duration, and elapsed time. Only the message timestamp changes,
-- preserving the existing public ordering/cursor contract for older clients.
-- Add one microsecond when the DB clock ties the latest visible row so UUID
-- ordering can never put the new user turn before the previous assistant row.
--
-- channel_ingested excludes sealed Slack/Lark batches, which can own multiple
-- user rows and must preserve their original provider order. A direct send
-- owns exactly one non-channel user row today; if direct batching is added,
-- this query must assign a stable per-row offset instead of one timestamp.
-- Retry children are excluded by the caller because their chat_input_task_id
-- names the root task rather than themselves. Stale dispatched reclaim bypasses
-- this query, so re-delivery does not move an already-visible turn.
--
-- Lock order is task row first (ClaimAgentTask), then this non-FK message-only
-- update. The visibility subqueries take no row locks, avoiding an inverse
-- message -> task lock edge with send/completion transactions.
WITH latest_visible AS (
    SELECT
        claimed_input.id AS claimed_input_id,
        claimed_input.created_at AS input_created_at,
        prior.created_at AS prior_created_at
    FROM chat_message AS claimed_input
    CROSS JOIN LATERAL (
        SELECT prior.created_at
        FROM chat_message AS prior
        WHERE prior.chat_session_id = claimed_input.chat_session_id
          AND prior.id != claimed_input.id
          AND NOT (
            prior.role = 'user'
            AND COALESCE(prior.task_id = ANY (ARRAY(
              SELECT queued_task.id
              FROM agent_task_queue AS queued_task
              WHERE queued_task.chat_session_id = claimed_input.chat_session_id
                AND queued_task.status = 'queued'
                AND queued_task.id <> (
                  SELECT head.id
                  FROM agent_task_queue AS head
                  WHERE head.chat_session_id = claimed_input.chat_session_id
                    AND head.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
                    AND head.context->>'two_factor_hold' IS NULL
                    AND head.regenerate_quick_actions_for IS NULL
                  ORDER BY
                    CASE
                      WHEN head.status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
                      WHEN head.status = 'deferred' THEN 1
                      ELSE 2
                    END,
                    head.priority DESC,
                    head.created_at ASC,
                    head.id ASC
                  LIMIT 1
                )
            )), FALSE)
          )
        ORDER BY prior.created_at DESC, prior.id DESC
        LIMIT 1
    ) AS prior
    WHERE claimed_input.task_id = @task_id
      AND claimed_input.role = 'user'
      AND NOT claimed_input.channel_ingested
      -- The adopted onboarding kickoff is never a visible row, so it has no
      -- turn boundary to correct — and reanchoring it would actively break the
      -- one thing its position controls. It is deliberately older than the
      -- member's message so the runtime reads "context, then their words";
      -- moving it to dispatch time reverses that, and because the batch's two
      -- rows would then share one timestamp, their order falls to random UUIDs
      -- (MUL-5827).
      AND claimed_input.message_kind <> 'onboarding_kickoff'
      AND claimed_input.message_kind <> 'project_kickoff'
)
UPDATE chat_message AS claimed_input
SET created_at = GREATEST(
    @dispatched_at::timestamptz,
    latest_visible.prior_created_at + interval '1 microsecond'
)
FROM latest_visible
WHERE claimed_input.id = latest_visible.claimed_input_id
  AND latest_visible.prior_created_at >= latest_visible.input_created_at;

-- name: ReanchorNextQueuedDirectChatInput :exec
-- An assistant outcome can make the next queued direct task the positional
-- head before a daemon claims it (MUL-5750). Its user row was persisted before
-- this reply, so move that still-hidden single-row input just after the reply.
-- Callers run this immediately after CreateChatMessage in the same transaction:
-- readers see either the old active head without the reply, or the settled
-- reply followed by the newly-visible head — never user B before assistant A.
-- Channel batches are excluded because their immutable provider ordering may
-- contain multiple user rows. Direct chat currently owns exactly one row; if
-- direct batching is added, assign stable per-row offsets here.
UPDATE chat_message AS queued_input
SET created_at = sqlc.arg('assistant_created_at')::timestamptz + interval '1 microsecond'
WHERE queued_input.chat_session_id = $1
  AND queued_input.role = 'user'
  AND NOT queued_input.channel_ingested
  -- Same exclusion, same reason as ReanchorClaimedDirectChatInput: the hidden
  -- kickoff has no visible position to fix, and moving it would put the
  -- product's context after the member's message inside one input batch.
  AND queued_input.message_kind <> 'onboarding_kickoff'
  AND queued_input.message_kind <> 'project_kickoff'
  AND queued_input.created_at <= sqlc.arg('assistant_created_at')::timestamptz
  AND EXISTS (
    SELECT 1
    FROM agent_task_queue AS queued_task
    WHERE queued_task.id = queued_input.task_id
      AND queued_task.chat_session_id = queued_input.chat_session_id
      AND queued_task.status = 'queued'
      AND queued_task.chat_input_task_id = queued_task.id
      AND queued_task.regenerate_quick_actions_for IS NULL
      AND queued_task.id = (
        SELECT head.id
        FROM agent_task_queue AS head
        WHERE head.chat_session_id = queued_input.chat_session_id
          AND head.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
          AND head.context->>'two_factor_hold' IS NULL
          AND head.regenerate_quick_actions_for IS NULL
        ORDER BY
          CASE
            WHEN head.status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
            WHEN head.status = 'deferred' THEN 1
            ELSE 2
          END,
          head.priority DESC,
          head.created_at ASC,
          head.id ASC
        LIMIT 1
      )
  );

-- name: ListChatMessagesPage :many
SELECT message.* FROM chat_message AS message
WHERE message.chat_session_id = $1
  AND message.message_kind != 'channel_command'
  AND NOT (
    message.role = 'user'
    AND COALESCE(message.task_id = ANY (ARRAY(
      SELECT task.id
      FROM agent_task_queue AS task
      WHERE task.chat_session_id = $1
        AND task.status = 'queued'
        AND task.id <> (
          SELECT head.id
          FROM agent_task_queue AS head
          WHERE head.chat_session_id = $1
            AND head.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
            AND head.context->>'two_factor_hold' IS NULL
            AND head.regenerate_quick_actions_for IS NULL
          ORDER BY
            CASE
              WHEN head.status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
              WHEN head.status = 'deferred' THEN 1
              ELSE 2
            END,
            head.priority DESC,
            head.created_at ASC,
            head.id ASC
          LIMIT 1
        )
    )), FALSE)
  )
  -- An open upper bound keeps the cursor in the index condition even
  -- when PostgreSQL reuses a generic plan across pages.
  AND (message.created_at, message.id) < (
    COALESCE(sqlc.narg('before_created_at')::timestamptz, 'infinity'::timestamptz),
    sqlc.narg('before_id')::uuid
  )
ORDER BY message.created_at DESC, message.id DESC
LIMIT $2;

-- name: GetChatMessage :one
SELECT * FROM chat_message
WHERE id = $1;

-- name: ListChatMessagesInSessionByIDs :many
-- Loads the originals behind quote replies. Scoped to the session so a stored
-- id can never expose another conversation.
SELECT * FROM chat_message
WHERE chat_session_id = @chat_session_id AND id = ANY(@ids::uuid[]);

-- name: SearchChatSessionMessages :many
-- Session-scoped keyword search over visible conversation messages for
-- `multica chat search`. Uses the existing (chat_session_id, created_at) index
-- to scan only this session's transcript, matches all supplied ILIKE patterns
-- (escaped by the caller with '\'), excludes all hidden/internal inputs
-- (project_checkin, wakeup, project_kickoff, onboarding_kickoff,
-- channel_command, no_response), compaction dividers, and queued future user
-- turns behind the active head (regardless of whether channel_context_revision
-- is pinned), and demotes visible automated check-in briefs (isolated, manual,
-- and autopilot chat_turn) below interactive discussion unless excluded.
SELECT
  message.id,
  message.role,
  message.content,
  message.message_kind,
  message.created_at,
  (
    message.role = 'assistant'
    AND (
      COALESCE((owner.context->>'isolated_session')::boolean, FALSE)
      OR COALESCE((owner.context->>'project_checkin')::boolean, FALSE)
      OR COALESCE((owner.context->>'autopilot_chat_turn')::boolean, FALSE)
    )
  )::boolean AS is_checkin
FROM chat_message AS message
LEFT JOIN agent_task_queue AS owner ON owner.id = message.task_id
WHERE message.chat_session_id = sqlc.arg('chat_session_id')
  AND message.message_kind IN ('message', 'onboarding_opening', 'project_notice')
  AND NOT (message.message_kind = 'project_notice' AND message.content = 'Earlier context organized')
  AND (
    sqlc.narg('channel_context_revision')::bigint IS NULL
    OR (
      (
        message.role = 'user'
        AND (
          message.channel_context_revision = sqlc.narg('channel_context_revision')::bigint
          OR (sqlc.narg('channel_context_revision')::bigint = 1 AND message.channel_context_revision IS NULL)
        )
      )
      OR (
        message.role != 'user'
        AND (
          owner.channel_context_revision = sqlc.narg('channel_context_revision')::bigint
          OR (sqlc.narg('channel_context_revision')::bigint = 1 AND owner.channel_context_revision IS NULL)
        )
      )
    )
  )
  AND NOT (
    message.role = 'user'
    AND COALESCE(message.task_id = ANY (ARRAY(
      SELECT task.id
      FROM agent_task_queue AS task
      WHERE task.chat_session_id = sqlc.arg('chat_session_id')
        AND task.status = 'queued'
        AND task.id <> (
          SELECT head.id
          FROM agent_task_queue AS head
          WHERE head.chat_session_id = sqlc.arg('chat_session_id')
            AND head.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
            AND head.context->>'two_factor_hold' IS NULL
            AND head.regenerate_quick_actions_for IS NULL
          ORDER BY
            CASE
              WHEN head.status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
              WHEN head.status = 'deferred' THEN 1
              ELSE 2
            END,
            head.priority DESC,
            head.created_at ASC,
            head.id ASC
          LIMIT 1
        )
    )), FALSE)
  )
  AND (
    NOT sqlc.arg('exclude_checkins')::boolean
    OR NOT (
      message.role = 'assistant'
      AND (
        COALESCE((owner.context->>'isolated_session')::boolean, FALSE)
        OR COALESCE((owner.context->>'project_checkin')::boolean, FALSE)
        OR COALESCE((owner.context->>'autopilot_chat_turn')::boolean, FALSE)
      )
    )
  )
  AND NOT EXISTS (
    SELECT 1
    FROM unnest(sqlc.arg('patterns')::text[]) AS pat
    WHERE message.content NOT ILIKE pat ESCAPE '\'
  )
ORDER BY
  (
    message.role = 'assistant'
    AND (
      COALESCE((owner.context->>'isolated_session')::boolean, FALSE)
      OR COALESCE((owner.context->>'project_checkin')::boolean, FALSE)
      OR COALESCE((owner.context->>'autopilot_chat_turn')::boolean, FALSE)
    )
  ) ASC,
  message.created_at DESC,
  message.id DESC
LIMIT sqlc.arg('row_limit');

-- name: GetVisibleChatMessageInSession :one
-- Loads a single visible message scoped strictly to chat_session_id (and
-- channel_context_revision when pinned) as the anchor for
-- `multica chat history --around <message_id>`. Uses the exact same visibility
-- filter as SearchChatSessionMessages so hidden inputs and queued future user
-- turns fail closed with pgx.ErrNoRows (404).
SELECT message.*
FROM chat_message AS message
LEFT JOIN agent_task_queue AS owner ON owner.id = message.task_id
WHERE message.id = sqlc.arg('id')
  AND message.chat_session_id = sqlc.arg('chat_session_id')
  AND message.message_kind IN ('message', 'onboarding_opening', 'project_notice')
  AND NOT (message.message_kind = 'project_notice' AND message.content = 'Earlier context organized')
  AND (
    sqlc.narg('channel_context_revision')::bigint IS NULL
    OR (
      (
        message.role = 'user'
        AND (
          message.channel_context_revision = sqlc.narg('channel_context_revision')::bigint
          OR (sqlc.narg('channel_context_revision')::bigint = 1 AND message.channel_context_revision IS NULL)
        )
      )
      OR (
        message.role != 'user'
        AND (
          owner.channel_context_revision = sqlc.narg('channel_context_revision')::bigint
          OR (sqlc.narg('channel_context_revision')::bigint = 1 AND owner.channel_context_revision IS NULL)
        )
      )
    )
  )
  AND NOT (
    message.role = 'user'
    AND COALESCE(message.task_id = ANY (ARRAY(
      SELECT task.id
      FROM agent_task_queue AS task
      WHERE task.chat_session_id = sqlc.arg('chat_session_id')
        AND task.status = 'queued'
        AND task.id <> (
          SELECT head.id
          FROM agent_task_queue AS head
          WHERE head.chat_session_id = sqlc.arg('chat_session_id')
            AND head.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
            AND head.context->>'two_factor_hold' IS NULL
            AND head.regenerate_quick_actions_for IS NULL
          ORDER BY
            CASE
              WHEN head.status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
              WHEN head.status = 'deferred' THEN 1
              ELSE 2
            END,
            head.priority DESC,
            head.created_at ASC,
            head.id ASC
          LIMIT 1
        )
    )), FALSE)
  );

-- name: ListChatMessagesBeforeAnchor :many
-- Returns visible messages strictly before an anchor (nearest-to-anchor first)
-- for `multica chat history --around <message_id>`, applying the exact same
-- visibility filter as SearchChatSessionMessages and GetVisibleChatMessageInSession.
SELECT message.*
FROM chat_message AS message
LEFT JOIN agent_task_queue AS owner ON owner.id = message.task_id
WHERE message.chat_session_id = sqlc.arg('chat_session_id')
  AND message.message_kind IN ('message', 'onboarding_opening', 'project_notice')
  AND NOT (message.message_kind = 'project_notice' AND message.content = 'Earlier context organized')
  AND (message.created_at, message.id) < (sqlc.arg('anchor_created_at')::timestamptz, sqlc.arg('anchor_id')::uuid)
  AND (
    sqlc.narg('channel_context_revision')::bigint IS NULL
    OR (
      (
        message.role = 'user'
        AND (
          message.channel_context_revision = sqlc.narg('channel_context_revision')::bigint
          OR (sqlc.narg('channel_context_revision')::bigint = 1 AND message.channel_context_revision IS NULL)
        )
      )
      OR (
        message.role != 'user'
        AND (
          owner.channel_context_revision = sqlc.narg('channel_context_revision')::bigint
          OR (sqlc.narg('channel_context_revision')::bigint = 1 AND owner.channel_context_revision IS NULL)
        )
      )
    )
  )
  AND NOT (
    message.role = 'user'
    AND COALESCE(message.task_id = ANY (ARRAY(
      SELECT task.id
      FROM agent_task_queue AS task
      WHERE task.chat_session_id = sqlc.arg('chat_session_id')
        AND task.status = 'queued'
        AND task.id <> (
          SELECT head.id
          FROM agent_task_queue AS head
          WHERE head.chat_session_id = sqlc.arg('chat_session_id')
            AND head.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
            AND head.context->>'two_factor_hold' IS NULL
            AND head.regenerate_quick_actions_for IS NULL
          ORDER BY
            CASE
              WHEN head.status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
              WHEN head.status = 'deferred' THEN 1
              ELSE 2
            END,
            head.priority DESC,
            head.created_at ASC,
            head.id ASC
          LIMIT 1
        )
    )), FALSE)
  )
ORDER BY message.created_at DESC, message.id DESC
LIMIT sqlc.arg('row_limit');

-- name: ListChatMessagesAfterAnchor :many
-- Returns visible messages strictly after an anchor (nearest-to-anchor first)
-- for `multica chat history --around <message_id>`, applying the exact same
-- visibility filter as SearchChatSessionMessages and GetVisibleChatMessageInSession.
SELECT message.*
FROM chat_message AS message
LEFT JOIN agent_task_queue AS owner ON owner.id = message.task_id
WHERE message.chat_session_id = sqlc.arg('chat_session_id')
  AND message.message_kind IN ('message', 'onboarding_opening', 'project_notice')
  AND NOT (message.message_kind = 'project_notice' AND message.content = 'Earlier context organized')
  AND (message.created_at, message.id) > (sqlc.arg('anchor_created_at')::timestamptz, sqlc.arg('anchor_id')::uuid)
  AND (
    sqlc.narg('channel_context_revision')::bigint IS NULL
    OR (
      (
        message.role = 'user'
        AND (
          message.channel_context_revision = sqlc.narg('channel_context_revision')::bigint
          OR (sqlc.narg('channel_context_revision')::bigint = 1 AND message.channel_context_revision IS NULL)
        )
      )
      OR (
        message.role != 'user'
        AND (
          owner.channel_context_revision = sqlc.narg('channel_context_revision')::bigint
          OR (sqlc.narg('channel_context_revision')::bigint = 1 AND owner.channel_context_revision IS NULL)
        )
      )
    )
  )
  AND NOT (
    message.role = 'user'
    AND COALESCE(message.task_id = ANY (ARRAY(
      SELECT task.id
      FROM agent_task_queue AS task
      WHERE task.chat_session_id = sqlc.arg('chat_session_id')
        AND task.status = 'queued'
        AND task.id <> (
          SELECT head.id
          FROM agent_task_queue AS head
          WHERE head.chat_session_id = sqlc.arg('chat_session_id')
            AND head.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
            AND head.context->>'two_factor_hold' IS NULL
            AND head.regenerate_quick_actions_for IS NULL
          ORDER BY
            CASE
              WHEN head.status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
              WHEN head.status = 'deferred' THEN 1
              ELSE 2
            END,
            head.priority DESC,
            head.created_at ASC,
            head.id ASC
          LIMIT 1
        )
    )), FALSE)
  )
ORDER BY message.created_at ASC, message.id ASC
LIMIT sqlc.arg('row_limit');

-- name: CreateChatTask :one
-- Fenced against workspace teardown: lock_task_owner_rows (migration 284)
-- locks the owners' workspace rows in the writer's own transaction and returns
-- false once they are gone, so this statement writes no row instead of stranding
-- a task in a workspace that has just been deleted (MUL-5999).
-- The chat sender (initiator) is a direct_human originator and accountable;
-- attribution provenance is stamped so this path is not a NULL-source enqueue
-- bypass (MUL-4302 §2).
--
-- chat_session_id has no foreign key to lean on (MUL-11572): the statement
-- takes FOR KEY SHARE on the session, as the key did, and writes no row once
-- the session is gone. The check does not depend on the agent row, so it may
-- lock the session first, which is the chat_session -> agent order every chat
-- path already takes (LockChatSessionForEnqueue, the session delete).
WITH enqueue_agent AS MATERIALIZED (
    SELECT a.id, COALESCE(a.runtime_id, sqlc.narg(runtime_id)::uuid) AS runtime_id
    FROM agent a
    WHERE a.id = sqlc.arg(agent_id)
      AND lock_task_owner_rows(a.id, NULL, COALESCE(a.runtime_id, sqlc.narg(runtime_id)::uuid))
    FOR KEY SHARE OF a
)
INSERT INTO agent_task_queue (
    agent_id, runtime_id, issue_id, status, priority, chat_session_id,
    initiator_user_id, originator_user_id, accountable_user_id, force_fresh_session, runtime_mcp_overlay,
    runtime_connected_apps, originator_source, trigger_evidence_kind, trigger_evidence_ref_id,
    fire_at, channel_context_revision, id, context, autopilot_run_id
)
SELECT
    sqlc.arg(agent_id), enqueue_agent.runtime_id, NULL,
    CASE WHEN sqlc.narg('fire_at')::timestamptz IS NULL THEN 'queued' ELSE 'deferred' END,
    sqlc.arg(priority), sqlc.narg(chat_session_id), sqlc.narg(initiator_user_id),
    sqlc.narg(originator_user_id),
    sqlc.narg(accountable_user_id),
    COALESCE(sqlc.narg('force_fresh_session')::boolean, FALSE),
    sqlc.narg(runtime_mcp_overlay),
    sqlc.narg(runtime_connected_apps),
    sqlc.narg(originator_source),
    sqlc.narg(trigger_evidence_kind),
    sqlc.narg(trigger_evidence_ref_id),
    sqlc.narg('fire_at')::timestamptz,
    sqlc.narg('channel_context_revision')::bigint,
    COALESCE(sqlc.narg('id')::uuid, gen_random_uuid()),
    sqlc.narg('context')::jsonb,
    sqlc.narg('autopilot_run_id')::uuid
FROM enqueue_agent
WHERE sqlc.narg(chat_session_id)::uuid IS NULL OR EXISTS (
    SELECT 1 FROM chat_session WHERE chat_session.id = sqlc.narg(chat_session_id) FOR KEY SHARE
)
RETURNING *;

-- name: PromoteChannelChatTasksIfMediaReady :many
-- Media completion may race with the 3s run batcher. Promote every original
-- channel task waiting for this session only after all unexpired media markers
-- are gone; retry/escalation/direct-chat deferred tasks are excluded. The
-- marker scan uses the same population as GetChannelMediaPendingUntil and the
-- seal: a channel_command turn belongs to no batch, so it must not hold a
-- deferred task back either.
UPDATE agent_task_queue AS task
SET status = 'queued', fire_at = now()
WHERE task.chat_session_id = @chat_session_id
  AND task.status = 'deferred'
  AND task.context->>'two_factor_hold' IS NULL
  AND task.issue_id IS NULL
  AND task.parent_task_id IS NULL
  AND task.escalation_for_task_id IS NULL
  AND NOT EXISTS (
      SELECT 1
      FROM chat_message AS message
      WHERE message.task_id = task.id
        AND message.role = 'user'
        AND message.channel_media_pending_until > now()
  )
RETURNING task.*;

-- name: SetChatTaskInputOwnerSelf :one
-- Stamps a freshly-created direct-chat task as the owner of its own input batch
-- (chat_input_task_id = id), so a later claim loads exactly the user messages
-- tagged with this task id (ListChatInputMessages) rather than scanning trailing
-- history. Runs in the same transaction as CreateChatTask + message ownership:
-- direct-send inserts one owned message, while channel enqueue seals its
-- trailing unowned batch. Legacy tasks keep chat_input_task_id NULL and retain
-- the trailing-history fallback during rolling deploys.
UPDATE agent_task_queue
SET chat_input_task_id = id
WHERE id = $1
RETURNING *;

-- name: GetLastChatTaskSession :one
-- Returns the most recent task in this chat session that managed to record a
-- session_id. Includes completed, failed AND cancelled tasks: each of them may
-- have established a real agent session, and we'd rather resume there than
-- start over and lose conversation memory. Used as a fallback when
-- chat_session.session_id is NULL, and as the authoritative generation-scoped
-- source for channel tasks. Resume-unsafe failures are excluded because
-- replaying those sessions deterministically reproduces the same terminal
-- state. Keep this list in sync with resumeUnsafeFailureReason and
-- GetLastTaskSession.
--
-- The plan depends on idx_agent_task_queue_chat_terminal_resume for the
-- terminal/cutoff scans and idx_agent_task_queue_chat_retired_session for the
-- retired set. Keep their partial predicates broad enough for every CTE here,
-- especially the NULL-session resume_overflow_at rows.
--
-- 'cancelled' is resumable and its absence was GH #6340: the user stops a turn
-- the agent had already started answering, and the next message starts from
-- nothing. A cancelled row only carries a session_id because the daemon pinned
-- one mid-flight (UpdateAgentTaskSession), which means the provider really did
-- emit that session — either the resume loaded or it opened a fresh one. The
-- user interrupted it; the provider did not reject it, so it is no more
-- suspect than a completed one. Cancellation records no failure_reason/error,
-- so the poison filters below have nothing to match and cancelled rows pass
-- them the way completed rows do. The remaining risk — a transcript killed
-- mid-tool-call that the provider later refuses — is caught downstream by
-- taskfailure.UnresumableHistory and retires the session on the next turn.
--
-- The regex pair mirrors GetLastTaskSession's provider-agnostic guard for an
-- empty message baked into the conversation history: both must match, and
-- both track emptyContentRe / historyMessageLocatorRe in
-- pkg/taskfailure/resume.go (GH #6066).
--
-- Selection is per-session, not per-row, and retired sessions are excluded —
-- both mirroring GetLastTaskSession, which this query had drifted away from.
-- A plain row-level filter reopens the poisoning wormhole GH #5975 closed on
-- the issue side: it drops the newest poisoned row for a session and then
-- happily falls back to an OLDER completed row carrying the same dead
-- session_id. Judging each session by its LATEST terminal state means a newer
-- poisoned row invalidates the whole session, while a genuinely different
-- healthy session stays eligible.
WITH retired_sessions AS (
    SELECT DISTINCT r.retired_session_id AS session_id
    FROM agent_task_queue r
    WHERE r.chat_session_id = sqlc.arg('chat_session_id')
      AND (
        sqlc.narg('channel_context_revision')::bigint IS NULL
        OR COALESCE(r.channel_context_revision, 1) = sqlc.narg('channel_context_revision')::bigint
      )
      AND r.retired_session_id IS NOT NULL
), resume_overflow_at AS (
    -- completed_at alone, where the issue-side twin coalesces four columns:
    -- this query already selects and orders by bare completed_at throughout,
    -- so the cutoff has to be measured on the same clock as the values it is
    -- compared against. Change both halves together if that ever moves.
    SELECT MAX(t.completed_at) AS at
    FROM agent_task_queue t
    WHERE t.chat_session_id = sqlc.arg('chat_session_id')
      AND (
        sqlc.narg('channel_context_revision')::bigint IS NULL
        OR COALESCE(t.channel_context_revision, 1) = sqlc.narg('channel_context_revision')::bigint
      )
      AND t.status = 'failed'
      AND (
        COALESCE(t.failure_reason, '') = 'codex_resume_oversized'
        OR (COALESCE(t.error, '') ILIKE '%thread/resume failed%' AND COALESCE(t.error, '') ILIKE '%token too long%')
      )
), latest_per_session AS (
    SELECT DISTINCT ON (t.session_id)
        t.session_id, t.work_dir, t.runtime_id, t.status, t.failure_reason,
        -- Match the issue resume query and taskfailure.WithoutCodebuddyProtocolSummary.
        regexp_replace(COALESCE(t.error, ''), '^\[codebuddy protocol: exit_code=-?[0-9]+ stdout_bytes=[0-9]+ stderr_bytes=[0-9]+ event_count=[0-9]+ invalid_event_count=[0-9]+ assistant_event_count=[0-9]+ tool_use_count=[0-9]+ saw_result=(true|false) result_is_error=(true|false) result_bytes=[0-9]+ last_assistant_bytes=[0-9]+ scanner_error=(true|false)\]$', '', 'gn') AS error,
        t.completed_at
    FROM agent_task_queue t
    WHERE t.chat_session_id = sqlc.arg('chat_session_id')
      AND (
        sqlc.narg('agent_id')::uuid IS NULL
        OR t.agent_id = sqlc.narg('agent_id')::uuid
      )
      AND (
        sqlc.narg('channel_context_revision')::bigint IS NULL
        OR COALESCE(t.channel_context_revision, 1) = sqlc.narg('channel_context_revision')::bigint
      )
      AND t.session_id IS NOT NULL
      AND t.status IN ('completed', 'failed', 'cancelled')
      AND NOT COALESCE((t.context->>'isolated_session')::boolean, FALSE)
    ORDER BY t.session_id, t.completed_at DESC
)
SELECT session_id, work_dir, runtime_id FROM latest_per_session
WHERE session_id NOT IN (SELECT session_id FROM retired_sessions)
  AND (
    (SELECT cs.session_rollover_at FROM chat_session cs WHERE cs.id = sqlc.arg('chat_session_id')) IS NULL
    OR completed_at > (SELECT cs.session_rollover_at FROM chat_session cs WHERE cs.id = sqlc.arg('chat_session_id'))
  )
  AND (
    status IN ('completed', 'cancelled')
    OR (
      status = 'failed'
      AND COALESCE(failure_reason, '') NOT IN ('iteration_limit', 'agent_fallback_message', 'codex_semantic_inactivity', 'agent_error.context_overflow', 'codex_resume_oversized', 'opencode_clock_skew')
      -- Older daemons also labeled an explicit provider filter api_invalid_request.
      -- Only override the generic 400 guard; independent history failures still apply.
      AND CASE WHEN error ILIKE '%400%' AND error ILIKE '%invalid_request_error%'
               THEN error ~* $filter$(?:^|[^a-z0-9_])(?:finish_reason|reason|code)["']?\s*[:=]\s*(?:"content_filter"|'content_filter'|content_filter(?:$|[\s"')},;\]]))$filter$
                    AND NOT starts_with(lower(error), 'claude ended the turn with stop_reason=refusal')
               ELSE COALESCE(failure_reason, '') <> 'api_invalid_request'
          END
      AND NOT (error ILIKE '%image dimensions exceed max allowed size%' AND error ILIKE '%image.source.base64.data%')
      -- Mirrors the GetLastTaskSession auth-resolution guard: a provider that
      -- cannot resolve its auth method fails deterministically on resume, and
      -- the classification is agent_error.unknown (resume-safe), so only this
      -- text guard keeps the dead session from being replayed. This and
      -- GetLastTaskSession must move together.
      -- Keep in sync with ResumeUnsafeFailure and GetLastTaskSession.
      -- The phrase itself lives in taskfailure.AuthMethodUnresolved, which the
      -- daemon's in-turn fresh-session retry reads (GH #6777). This guard stays
      -- because it is the only protection for rows an older daemon wrote.
      AND NOT (COALESCE(error, '') ILIKE '%could not resolve authentication method%')
      AND NOT (COALESCE(error, '') ~* 'must not be empty|must be non-?empty|must have non-?empty|non-?empty content|cannot be empty|should not be empty'
               AND COALESCE(error, '') ~* 'role[^a-z0-9]{0,2}assistant|assistant message|message at position|messages\.[0-9]|messages\[[0-9]')
      -- MUL-8188: a runtime that names its own transcript invalid (Kiro panics
      -- with "invalid conversation history received" on every prompt) replays
      -- the same failure on every resume. Mirrors taskfailure.UnresumableHistory.
      AND NOT (COALESCE(error, '') ILIKE '%invalid conversation history%')
      -- A request over the model's input token limit ("~1234567 input tokens,
      -- but <model> supports up to 1000000 tokens") is rebuilt from the same
      -- transcript on resume. Per-minute quotas worded the same way are rate
      -- limits, not a full window. Mirrors taskfailure.InputTokensOverModelLimit.
      AND NOT (COALESCE(error, '') ~* '[0-9][0-9,]*\s+input tokens\y.{0,200}\ysupports up to\s+[0-9][0-9,]*\s+tokens\y'
               AND COALESCE(error, '') !~* 'per minute|rate limit|rate_limit_error|(^|[^0-9a-z])(tpm|rpm)([^0-9a-z]|$)')
    )
  )
  -- MUL-5722, mirroring GetLastTaskSession: an overflowed resume records no
  -- session, so exclude by time instead of by matching the failed row. Note
  -- this only guards the FALLBACK for legacy tasks — the claim handler reads
  -- chat_session.session_id first for them, so a pointer still naming the
  -- oversized thread has to be cleared at fail time (see FailTask) to be
  -- covered. Context-scoped channel tasks resolve directly from this query.
  AND (
    (SELECT at FROM resume_overflow_at) IS NULL
    OR completed_at > (SELECT at FROM resume_overflow_at)
  )
ORDER BY completed_at DESC
LIMIT 1;

-- name: HasActiveChatTaskForSession :one
-- True while ANY task — a normal user turn OR a background quick-actions
-- regenerate — is in flight for the session (contrast GetPendingChatTask, which
-- hides regenerate passes from the UI). A quick-actions refresh is refused when
-- this is true: a running turn is about to change the latest reply, so the
-- target we'd resume is already stale even before its assistant row lands; and a
-- second concurrent regenerate would double-spend quota on the same turn. Read
-- inside the same session lock as the enqueue so it cannot race a sibling insert
-- (MUL-5149 review §1/§2).
--
-- 'deferred' is included: an auto-retry armed with a backoff fire_at is inserted
-- deferred (CreateRetryTask), and provider_network's final chat attempt waits
-- ~5s that way. During that window the failed turn has written no assistant row,
-- so the latest-persisted check still points at the OLD turn — omitting deferred
-- would let a refresh resume a session the retry is about to advance and attach
-- the new turn's suggestions to the old one (MUL-5149 re-review §1).
SELECT EXISTS (
  SELECT 1 FROM agent_task_queue
  WHERE chat_session_id = $1
    AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
) AS has_active;

-- name: GetChatSendPosition :one
-- Match ListPendingChatTasksForSession's visible head, including deferred
-- retries. Only automatic follow-ups behind this exact turn block overtaking.
WITH head AS (
    SELECT id
    FROM agent_task_queue
    WHERE chat_session_id = $1
      AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
      AND context->>'two_factor_hold' IS NULL
      AND regenerate_quick_actions_for IS NULL
    ORDER BY
        CASE
            WHEN status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
            WHEN status = 'deferred' THEN 1
            ELSE 2
        END,
        priority DESC, created_at ASC, id ASC
    LIMIT 1
)
SELECT head.id, EXISTS (
    SELECT 1 FROM agent_task_queue AS followup
    WHERE followup.chat_session_id = $1
      AND followup.status = 'queued'
      AND followup.context->>'queue_after_task_id' = head.id::text
) AS keep_order
FROM head;

-- name: GetPendingChatTask :one
-- Returns the most recent in-flight task for a chat session, if any.
-- Used by the frontend to recover pending state after refresh / reopen.
-- created_at is the anchor for the chat StatusPill timer (it computes
-- elapsed = now - task.created_at), so the pill survives refresh / reopen
-- without "resetting to 0s".
SELECT id, status, created_at FROM agent_task_queue
WHERE chat_session_id = $1 AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')
  -- Background quick-actions regeneration passes are invisible to the chat UI:
  -- they own no assistant turn and must not raise the StatusPill or disable the
  -- composer (MUL-5149 refresh follow-up).
  AND regenerate_quick_actions_for IS NULL
ORDER BY created_at DESC
LIMIT 1;

-- name: ListPendingChatTasksForSession :many
-- Returns a claimed task first, then a deferred retry, followed by prioritized
-- then FIFO queued work. See the shared visible-head invariant above
-- ListChatMessages; changing this order requires changing every selector named
-- there in the same patch.
-- The message lateral join reads only the immutable input owned by each task;
-- it avoids loading the session's complete message history just to render a
-- one-line queue preview. GetPendingChatTask remains for legacy callers that
-- only need an existence check.
SELECT
    task.id,
    task.agent_id,
    task.status,
    task.priority,
    task.created_at,
    -- Only meaningful while status is waiting_local_directory: the daemon
    -- stamps which directory this task is parked on and who holds it, so the
    -- StatusPill can say why it is not moving. Stale on any other status; the
    -- renderer reads it only for the waiting one.
    task.wait_reason,
    task.autopilot_run_id,
    COALESCE(task.context->>'queue_after_task_id', '')::text AS queue_after_task_id,
    (task.context->>'two_factor_hold' IS NOT NULL)::bool AS needs_verification,
    task.originator_user_id,
    message.id AS message_id,
    message.quoted_message_id,
    COALESCE(message.content, '')::text AS content,
    COALESCE(message.message_kind, 'message')::text AS message_kind,
    message.wakeup_id
FROM agent_task_queue AS task
LEFT JOIN LATERAL (
    SELECT input.id, input.content, input.message_kind, input.wakeup_id, input.quoted_message_id
    FROM chat_message AS input
    WHERE input.task_id = COALESCE(task.chat_input_task_id, task.id)
      AND input.role = 'user'
    ORDER BY input.created_at ASC, input.id ASC
    LIMIT 1
) AS message ON TRUE
WHERE task.chat_session_id = $1
  AND task.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
  AND task.regenerate_quick_actions_for IS NULL
ORDER BY
    CASE
      WHEN task.status IN ('dispatched', 'running', 'waiting_local_directory') THEN 0
      -- Waiting for two-step verification: never the session's current turn.
      WHEN task.context->>'two_factor_hold' IS NOT NULL THEN 3
      WHEN task.status = 'deferred' THEN 1
      ELSE 2
    END,
    task.priority DESC,
    task.created_at ASC,
    task.id ASC;

-- name: PrioritizeQueuedChatTask :one
WITH target AS MATERIALIZED (
  SELECT candidate.id
  FROM agent_task_queue AS candidate
  WHERE candidate.id = sqlc.arg('id')
    AND candidate.chat_session_id = sqlc.arg('chat_session_id')
    AND candidate.status = 'queued'
    -- "Send now" is valid only while there is a visible claimed task for the
    -- client to cancel. If the visible head is still queued (or deferred), the
    -- selected row would otherwise replace it without any active_task_id.
    AND EXISTS (
      SELECT 1
      FROM agent_task_queue AS active
      WHERE active.chat_session_id = sqlc.arg('chat_session_id')
        AND active.status IN ('dispatched', 'running', 'waiting_local_directory')
        AND active.regenerate_quick_actions_for IS NULL
    )
  FOR UPDATE
), demoted AS (
  UPDATE agent_task_queue AS queued
  SET priority = 3
  WHERE queued.chat_session_id = sqlc.arg('chat_session_id')
    AND queued.id <> sqlc.arg('id')
    AND queued.status = 'queued'
    AND queued.priority >= 4
    AND EXISTS (SELECT 1 FROM target)
), prioritized AS (
  UPDATE agent_task_queue AS selected
  SET priority = 4
  FROM target
  WHERE selected.id = target.id
  RETURNING selected.id
)
SELECT
  prioritized.id AS task_id,
  (
    SELECT active.id
    FROM agent_task_queue AS active
    WHERE active.chat_session_id = sqlc.arg('chat_session_id')
      AND active.status IN ('dispatched', 'running', 'waiting_local_directory')
      AND active.regenerate_quick_actions_for IS NULL
    ORDER BY active.created_at ASC, active.id ASC
    LIMIT 1
  )::uuid AS active_task_id
FROM prioritized;

-- name: UpdateQueuedChatTaskOrder :exec
-- Reorders queued follow-ups without creating priority tiers above existing
-- tasks or disturbing the session's positional head. Callers hold
-- GetAgentForClaimUpdate so ClaimNextTask cannot interleave mid-permutation.
UPDATE agent_task_queue
SET priority = sqlc.arg('priority'),
    created_at = sqlc.arg('created_at')
WHERE id = sqlc.arg('id')
  AND chat_session_id = sqlc.arg('chat_session_id')
  AND status = 'queued';

-- name: UpdateQueuedChatMessageContent :one
-- Edits the user prompt of a still-queued follow-up in place without
-- cancelling the task or touching the caller's active composer draft.
UPDATE chat_message
SET content = sqlc.arg('content')
WHERE id = sqlc.arg('id')
  AND chat_session_id = sqlc.arg('chat_session_id')
  AND role = 'user'
  AND message_kind = 'message'
RETURNING id, content, created_at;

-- name: ListPendingChatTasksByCreator :many
-- Aggregate view of all in-flight chat tasks owned by a given creator in a
-- workspace. Drives the FAB's "running" indicator when the chat window is
-- closed and no single session's query is active.
--
-- Returns cs.agent_id so the handler can filter tasks belonging to private
-- agents the caller has lost access to using the already-loaded `allowed`
-- set — no second ListAllChatSessionsByCreator scan on the hot path.
--
-- atq.chat_session_id IS NOT NULL is redundant given the JOIN, but stated
-- explicitly so the planner can prove the query predicate is a subset of the
-- idx_agent_task_queue_chat_pending_v3 partial-index predicate and use it.
SELECT atq.id AS task_id, atq.status, atq.chat_session_id, cs.agent_id
FROM agent_task_queue atq
JOIN chat_session cs ON cs.id = atq.chat_session_id
WHERE atq.chat_session_id IS NOT NULL
  AND atq.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
  -- Exclude background quick-actions regeneration passes: they own no assistant
  -- turn and must not surface as "running" chat work (MUL-5149 refresh follow-up).
  AND atq.regenerate_quick_actions_for IS NULL
  -- A run held for two-step verification waits for a person (MUL-12583).
  AND atq.context->>'two_factor_hold' IS NULL
  AND cs.is_project_main = FALSE
  AND NOT cs.is_project_channel
  AND cs.workspace_id = $1
  AND cs.creator_id = $2
ORDER BY atq.created_at DESC;

-- name: HasPendingChatTasksByCreator :one
-- Boolean fast-path for the FAB's "running" indicator. Returns a single
-- EXISTS row instead of the full task list, so the planner can stop at the
-- first matching in-flight task (LIMIT 1 semantics via EXISTS).
--
-- Permission filtering is baked into the query: agent_id = ANY($3) restricts
-- the result to the agents the caller may currently see, so a member who lost
-- access to a private agent never gets a true from a task they can no longer
-- reach. The handler must pass its resolved accessible-agent id set as $3;
-- an empty array yields false.
SELECT EXISTS (
  SELECT 1
  FROM agent_task_queue atq
  JOIN chat_session cs ON cs.id = atq.chat_session_id
  WHERE atq.chat_session_id IS NOT NULL
    AND atq.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
    -- Background quick-actions regeneration passes own no visible turn and must
    -- never light the FAB "running" indicator (MUL-5149 refresh follow-up).
    AND atq.regenerate_quick_actions_for IS NULL
    -- Nor does a run held for two-step verification (MUL-12583).
    AND atq.context->>'two_factor_hold' IS NULL
    AND cs.is_project_main = FALSE
    AND NOT cs.is_project_channel
    AND cs.workspace_id = sqlc.arg(workspace_id)
    AND cs.creator_id = sqlc.arg(creator_id)
    AND cs.agent_id = ANY(sqlc.arg(agent_ids)::uuid[])
) AS has_pending;

-- name: MarkChatSessionRead :exec
-- Advances the read cursor to now, dropping the session's unread_count to 0.
UPDATE chat_session SET last_read_at = now()
WHERE id = $1;

-- name: ChatSessionHasUserMessage :one
-- Reports whether a session has any human (role='user') message yet. Used to
-- scope the is_agent_intro self-introduction prompt to the very first,
-- server-driven turn: an intro session starts with zero user messages, so the
-- opening run gets the "introduce yourself" prompt. Once the creator replies,
-- later turns in the same session must fall back to the normal reply prompt
-- instead of repeating the introduction every turn (MUL-4259).
SELECT EXISTS (
    SELECT 1 FROM chat_message
    WHERE chat_session_id = $1 AND role = 'user'
) AS has_user_message;

-- name: ChatSessionHasPublicUserMessage :one
SELECT EXISTS (
    SELECT 1 FROM chat_message
    WHERE chat_session_id = $1
      AND role = 'user'
      AND message_kind != 'channel_command'
) AS has_public_user_message;

-- name: CreateChatDraftRestore :one
-- Persists the deferred-cancellation draft restore (#5219) in the same tx
-- that deletes the triggering user message: the chat:cancel_finalized
-- broadcast is best-effort, so an offline client recovers the draft from
-- this row instead. id is the deleted message's id. Passing created_at
-- preserves original message send order when multiple queued follow-ups are
-- restored in a single transaction.
INSERT INTO chat_draft_restore (id, chat_session_id, task_id, content, attachment_ids, created_at, quoted_message_id)
VALUES ($1, $2, $3, $4, $5, COALESCE(sqlc.narg('created_at')::timestamptz, now()), sqlc.narg('quoted_message_id')::uuid)
RETURNING *;

-- name: ListChatDraftRestoresBySession :many
SELECT * FROM chat_draft_restore
WHERE chat_session_id = $1
ORDER BY created_at ASC, id ASC;

-- name: DeleteChatDraftRestore :execrows
-- Idempotent consume: deleting an already-consumed restore matches no row.
DELETE FROM chat_draft_restore
WHERE id = $1 AND chat_session_id = $2;

-- name: DeleteChatDraftRestoresBySession :exec
-- chat_draft_restore carries no chat_session FK (MUL-3515), so DeleteChatSession
-- prunes its pending restores in the same tx that deletes the session.
DELETE FROM chat_draft_restore
WHERE chat_session_id = $1;

-- The chat_session row lock is the mutual-exclusion protocol between the
-- draft-restore writer (FinalizeDeferredCancelledChat) and every deleter of a
-- chat_session or one of its cascade parents. Without an FK, an INSERT into
-- chat_draft_restore takes no lock on its session, so a prune-then-delete would
-- otherwise miss a restore committed after its snapshot and strand it — with the
-- user's prompt in it — forever (#5219).
--
-- The contract, held by all five paths below:
--   deleter:   lock the sessions FOR UPDATE -> prune restores -> delete the parent
--   finalizer: lock the session FOR UPDATE  -> insert the restore
-- Whoever locks first wins: a finalizer that got there first commits its row
-- before the deleter's prune statement takes its snapshot, so the prune sweeps
-- it; a deleter that got there first leaves no session for the finalizer to
-- lock, so it never inserts.
--
-- Lock order is chat_session -> agent_task_queue everywhere (the finalizer locks
-- the session before claiming its task) so the deleters' task cleanup cannot
-- deadlock against it.
--
-- The single-session delete path needs no new query: it already holds
-- LockChatSessionForDelete (same FOR UPDATE row lock) across its prune.

-- name: LockChatSessionForTask :one
-- The finalizer's half of the protocol. No rows means the session is already
-- gone (its delete detaches the task, DetachTasksFromChatSession), so there is
-- nothing to lock and nothing to restore into.
SELECT cs.id, cs.is_project_channel
FROM agent_task_queue t
JOIN chat_session cs ON cs.id = t.chat_session_id
WHERE t.id = $1
FOR UPDATE OF cs;

-- name: LockChatSessionsByWorkspace :many
-- ORDER BY id: a stable lock order keeps two concurrent deleters from
-- deadlocking against each other.
SELECT id FROM chat_session
WHERE workspace_id = $1
ORDER BY id
FOR UPDATE;

-- name: LockRuntimeTeardownChatSessions :exec
-- Serialize session writers without blocking task inserts that need KEY SHARE
-- on the session while holding an agent lock. User sessions can also reference
-- the runtime directly: its deletion detaches those references. The ARRAY
-- subquery keeps both arms on their chat_session indexes (a BitmapOr); a join
-- against agent here falls back to scanning both tables.
SELECT cs.id FROM chat_session cs
WHERE cs.runtime_id = ANY(@runtime_ids::uuid[])
   OR cs.agent_id = ANY(ARRAY(
       SELECT a.id FROM agent a
       WHERE a.runtime_id = ANY(@runtime_ids::uuid[]) AND a.kind = 'system'
   ))
ORDER BY cs.id
FOR NO KEY UPDATE OF cs;

-- name: LockLateRuntimeTeardownChatSessions :exec
-- A session created before we locked its carrier may have been missed by
-- the first scan. Fail without waiting if a writer now holds that session.
SELECT cs.id FROM chat_session cs
WHERE cs.runtime_id = ANY(@runtime_ids::uuid[])
   OR cs.agent_id = ANY(ARRAY(
       SELECT a.id FROM agent a
       WHERE a.runtime_id = ANY(@runtime_ids::uuid[]) AND a.kind = 'system'
   ))
ORDER BY cs.id
FOR UPDATE OF cs NOWAIT;

-- name: DeleteChatDraftRestoresBySystemRuntimeAgents :exec
-- Hard-deleting a runtime's system agents deletes their sessions, and without
-- an FK a pending restore (which still holds the user's prompt text) would be
-- stranded forever. Prune them in the same tx, BEFORE the agent rows go: the
-- join below needs them. Mirrors DeleteChannelInstallationsBySystemRuntimeAgents.
--
-- Only system agents are hard-deleted on runtime teardown since MUL-5559; user
-- agents (archived or not) are unbound and keep their sessions and restores.
DELETE FROM chat_draft_restore
WHERE chat_session_id IN (
    SELECT cs.id FROM chat_session cs
    JOIN agent a ON a.id = cs.agent_id
    WHERE a.runtime_id = $1 AND a.kind = 'system'
);

-- name: GetChatMessageByTaskAssistant :one
-- The completed turn's assistant outcome row, for the quick-actions
-- supplement path (daemon suggestion pass finishing after chat:done).
SELECT * FROM chat_message
WHERE task_id = $1 AND role = 'assistant'
ORDER BY created_at DESC
LIMIT 1;

-- name: TaskInputIsOnboardingKickoffOnly :one
-- Whether this input batch is a kickoff and NOTHING else — the shape only a
-- pre-MUL-5827 opening task has, where the kickoff was a turn of its own.
--
-- Reachable exclusively during a rolling deploy: a kickoff task enqueued by the
-- old server and claimed by the new one. The reply to it is still that member's
-- opening, so it still has to be stamped, or their session permanently renders
-- without the starter cards (the kind is persisted; nothing recomputes it).
--
-- The "and nothing else" half is what makes this safe to keep: an input batch
-- that pairs the kickoff with a real member message is the NEW shape, and
-- stamping that turn would render the starter cards a second time under a reply
-- that is not an opening.
--
-- Delete this once no pre-deploy kickoff tasks can still be in flight; nothing
-- creates this shape any more.
--
-- $1 is the INPUT-OWNING task id — COALESCE(task.chat_input_task_id, task.id),
-- i.e. chatInputOwnerID — never a retry clone's own id, since the whole retry
-- chain consumes the root's input batch (MUL-4351).
SELECT
    EXISTS (
        SELECT 1 FROM chat_message AS kickoff
        WHERE kickoff.task_id = sqlc.arg(task_id)
          AND kickoff.role = 'user'
          AND kickoff.message_kind = 'onboarding_kickoff'
    )
    AND NOT EXISTS (
        SELECT 1 FROM chat_message AS typed
        WHERE typed.task_id = sqlc.arg(task_id)
          AND typed.role = 'user'
          AND typed.message_kind <> 'onboarding_kickoff'
    ) AS kickoff_only;

-- name: CreateMikaOnboardingOpening :one
-- Mika's opening reply, written by the server rather than produced by an agent
-- run (MUL-5827). Paired with the hidden kickoff row in one transaction, which
-- is why created_at is derived instead of defaulted: now() is the TRANSACTION
-- timestamp, so both rows would land on the identical microsecond, and the
-- session-list LATERAL picks the last message with `ORDER BY created_at DESC
-- LIMIT 1` and no tiebreaker (ids are random UUIDs, not monotonic). A tie there
-- can select the kickoff, whose kind makes buildChatLastMessage return nil — so
-- a session that onboarded perfectly reports no last message and the "Start
-- with Mika" recovery card reappears. One microsecond makes the order total.
--
-- task_id stays NULL: no agent run produced this row, and nothing may treat it
-- as a turn to regenerate or resume.
--
-- Locks the session FOR KEY SHARE as CreateChatMessage does (MUL-11572).
INSERT INTO chat_message (chat_session_id, role, content, message_kind, created_at, id)
SELECT
    sqlc.arg(chat_session_id),
    'assistant',
    sqlc.arg(content),
    'onboarding_opening',
    sqlc.arg(kickoff_created_at)::timestamptz + interval '1 microsecond',
    COALESCE(sqlc.narg('id')::uuid, gen_random_uuid())
WHERE EXISTS (
    SELECT 1 FROM chat_session WHERE chat_session.id = sqlc.arg(chat_session_id) FOR KEY SHARE
)
RETURNING *;

-- name: AdoptOrphanOnboardingKickoff :exec
-- Hands the session's unowned kickoff row to the member's first real turn.
--
-- The kickoff is written with no task_id (nothing runs for the opening any
-- more), so it would never reach a runtime on its own. Adopting it into the
-- first send's input batch is what carries the onboarding skill instruction and
-- the profile block into the run that does the first real work — and, because
-- the kickoff quotes the opening the member already read, what stops Mika from
-- introducing herself a second time.
--
-- Idempotent by construction: exactly one such row can exist per session, and
-- the task_id IS NULL predicate means later sends adopt nothing.
UPDATE chat_message
SET task_id = $2
WHERE chat_session_id = $1
  AND role = 'user'
  AND message_kind = 'onboarding_kickoff'
  AND task_id IS NULL;

-- name: GetLatestAssistantChatMessageForSession :one
-- The session's most recent assistant turn, used as the regeneration target
-- when the user clicks "refresh" on the quick-actions row (MUL-5149). Only rows
-- with a task_id qualify — the daemon suggest supplement keys off task_id and
-- a resume needs a real completed turn to resume from.
SELECT * FROM chat_message
WHERE chat_session_id = $1 AND role = 'assistant' AND task_id IS NOT NULL
ORDER BY created_at DESC
LIMIT 1;

-- name: SetChatMessageQuickActionsByTask :one
UPDATE chat_message
SET quick_actions = $2
WHERE id = (
    SELECT inner_msg.id FROM chat_message AS inner_msg
    WHERE inner_msg.task_id = $1 AND inner_msg.role = 'assistant'
    ORDER BY inner_msg.created_at DESC
    LIMIT 1
)
RETURNING *;

-- name: GetOldestActiveChatSessionForCreatorAgent :one
-- Identity for "this member's conversation with this agent", independent of
-- the session title. Mika's onboarding session used to be matched on its
-- localized title from the client, which made the lookup both racy and
-- language-dependent. Oldest wins so the answer stays stable once a member
-- has opened more than one session with the same agent.
SELECT * FROM chat_session
WHERE workspace_id = $1
  AND creator_id = $2
  AND agent_id = $3
  AND status = 'active'
  AND is_project_main = FALSE
  AND NOT is_project_channel
ORDER BY created_at ASC
LIMIT 1;

-- name: ListChatTaskInputOwnersByTaskIDs :many
-- Resolves the input-owner task ID (chat_input_task_id, defaulting to id)
-- for a batch of chat task IDs so failed auto-retry assistant messages can
-- link back to their originating user / wakeup / project_checkin input row
-- without changing chat_message.task_id (which identifies the attempt's
-- execution transcript).
SELECT id, COALESCE(chat_input_task_id, id)::uuid AS input_task_id
FROM agent_task_queue
WHERE id = ANY(sqlc.arg(task_ids)::uuid[]);

-- name: MarkAllChatSessionsRead :many
-- Advances last_read_at for every unread, active, visible chat session owned by
-- creator_id in workspace_id without touching updated_at. Returns updated IDs
-- so the caller can broadcast a single batch-read WebSocket event.
UPDATE chat_session AS cs
SET last_read_at = now()
WHERE cs.workspace_id = $1
  AND cs.creator_id = $2
  AND cs.status = 'active'
  AND cs.is_project_main = FALSE
  AND cs.agent_id = ANY(sqlc.arg('allowed_agent_ids')::uuid[])
  AND (
    cs.explicitly_created_at IS NOT NULL
    OR EXISTS (
      SELECT 1 FROM chat_message lm
      WHERE lm.chat_session_id = cs.id
        AND lm.message_kind != 'channel_command'
    )
  )
  AND EXISTS (
    SELECT 1 FROM chat_message m
    WHERE m.chat_session_id = cs.id
      AND m.role = 'assistant'
      AND m.created_at > cs.last_read_at
  )
RETURNING cs.id;

-- name: ArchiveAllChatSessions :many
-- Archives every active, visible chat session owned by creator_id in
-- workspace_id except the three protected classes: pinned, running
-- (queued/dispatched/running/waiting_local_directory/deferred excluding
-- quick-actions regenerations), and actively channel-bound sessions.
UPDATE chat_session AS cs
SET status = 'archived',
    updated_at = now()
WHERE cs.workspace_id = $1
  AND cs.creator_id = $2
  AND cs.status = 'active'
  AND cs.is_project_main = FALSE
  AND cs.pinned_at IS NULL
  AND cs.agent_id = ANY(sqlc.arg('allowed_agent_ids')::uuid[])
  AND (
    cs.explicitly_created_at IS NOT NULL
    OR EXISTS (
      SELECT 1 FROM chat_message lm
      WHERE lm.chat_session_id = cs.id
        AND lm.message_kind != 'channel_command'
    )
  )
  AND NOT EXISTS (
    SELECT 1 FROM agent_task_queue atq
    WHERE atq.chat_session_id = cs.id
      AND atq.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
      AND atq.regenerate_quick_actions_for IS NULL
  )
  AND NOT EXISTS (
    SELECT 1 FROM channel_chat_session_binding b
    WHERE b.chat_session_id = cs.id
      AND b.retired_at IS NULL
  )
RETURNING cs.id, cs.updated_at;

-- name: ArchiveAllReadChatSessions :many
-- Same safety guards as ArchiveAllChatSessions, restricted to sessions with
-- no unread assistant messages.
UPDATE chat_session AS cs
SET status = 'archived',
    updated_at = now()
WHERE cs.workspace_id = $1
  AND cs.creator_id = $2
  AND cs.status = 'active'
  AND cs.is_project_main = FALSE
  AND cs.pinned_at IS NULL
  AND cs.agent_id = ANY(sqlc.arg('allowed_agent_ids')::uuid[])
  AND (
    cs.explicitly_created_at IS NOT NULL
    OR EXISTS (
      SELECT 1 FROM chat_message lm
      WHERE lm.chat_session_id = cs.id
        AND lm.message_kind != 'channel_command'
    )
  )
  AND NOT EXISTS (
    SELECT 1 FROM chat_message m
    WHERE m.chat_session_id = cs.id
      AND m.role = 'assistant'
      AND m.created_at > cs.last_read_at
  )
  AND NOT EXISTS (
    SELECT 1 FROM agent_task_queue atq
    WHERE atq.chat_session_id = cs.id
      AND atq.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
      AND atq.regenerate_quick_actions_for IS NULL
  )
  AND NOT EXISTS (
    SELECT 1 FROM channel_chat_session_binding b
    WHERE b.chat_session_id = cs.id
      AND b.retired_at IS NULL
  )
RETURNING cs.id, cs.updated_at;

-- name: CountProtectedActiveChatSessions :one
-- Counts active, visible sessions protected from bulk archiving across the three
-- safeguard classes: pinned, running/queued/deferred (excluding quick-actions
-- regenerations), and actively channel-bound.
SELECT count(*)::int
FROM chat_session AS cs
WHERE cs.workspace_id = $1
  AND cs.creator_id = $2
  AND cs.status = 'active'
  AND cs.is_project_main = FALSE
  AND cs.agent_id = ANY(sqlc.arg('allowed_agent_ids')::uuid[])
  AND (
    cs.explicitly_created_at IS NOT NULL
    OR EXISTS (
      SELECT 1 FROM chat_message lm
      WHERE lm.chat_session_id = cs.id
        AND lm.message_kind != 'channel_command'
    )
  )
  AND (
    cs.pinned_at IS NOT NULL
    OR EXISTS (
      SELECT 1 FROM agent_task_queue atq
      WHERE atq.chat_session_id = cs.id
        AND atq.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred')
        AND atq.regenerate_quick_actions_for IS NULL
    )
    OR EXISTS (
      SELECT 1 FROM channel_chat_session_binding b
      WHERE b.chat_session_id = cs.id
        AND b.retired_at IS NULL
    )
  );

-- name: BatchUnarchiveChatSessions :many
-- Restores a caller-specified batch of archived, visible chat sessions owned
-- by creator_id in workspace_id back to active without altering last_read_at
-- so prior unread state is preserved.
UPDATE chat_session AS cs
SET status = 'active',
    updated_at = now()
WHERE cs.workspace_id = $1
  AND cs.creator_id = $2
  AND cs.id = ANY(sqlc.arg('session_ids')::uuid[])
  AND cs.status = 'archived'
  AND cs.is_project_main = FALSE
  AND cs.agent_id = ANY(sqlc.arg('allowed_agent_ids')::uuid[])
  AND (
    cs.explicitly_created_at IS NOT NULL
    OR EXISTS (
      SELECT 1 FROM chat_message lm
      WHERE lm.chat_session_id = cs.id
        AND lm.message_kind != 'channel_command'
    )
  )
RETURNING cs.id, cs.updated_at;
