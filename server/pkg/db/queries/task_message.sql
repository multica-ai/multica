-- name: GetTaskMessageReportTarget :one
-- Everything ReportTaskMessages reads before it writes a batch, in one round
-- trip (MUL-11279): the task's links, the workspace of its issue or chat
-- session, the runtime it is bound to, and who may read its agent's tool
-- details. Each running task reports several times a second, and these were
-- four separate whole-row reads (task, issue, runtime, agent) on every batch.
-- Only the columns the handler uses are selected; issue.description and the
-- task's JSONB columns can be large. The issue's project goes out on the
-- batch's realtime events, so the private project audience is decided from
-- this read rather than from a per-replica cache (MUL-11337).
--
-- Every join is LEFT so a missing row reads as NULLs rather than hiding the
-- task: the handler applies the same not-found rules the separate reads did.
-- A missing agent reads as restricted with no readers, the answer
-- loadToolDetailsAudience gives when the agent row is gone. The readers list
-- is the one GetAgentToolDetailsReaders builds; keep the two in step. It is
-- only built for a batch the handler will broadcast (an issue or chat run
-- whose log was not cleared): other runs never read it, and in a large
-- workspace it is the most expensive part of this query.
SELECT
    t.id,
    t.issue_id,
    t.chat_session_id,
    t.runtime_id,
    t.transcript_purged_at,
    i.workspace_id AS issue_workspace_id,
    i.project_id AS issue_project_id,
    cs.workspace_id AS chat_session_workspace_id,
    (CASE WHEN NOT cs.is_project_channel THEN cs.creator_id END)::uuid AS chat_session_owner_id,
    rt.workspace_id AS runtime_workspace_id,
    rt.daemon_id AS runtime_daemon_id,
    rt.owner_id AS runtime_owner_id,
    COALESCE(a.tool_details_visibility, 'restricted')::text AS tool_details_visibility,
    CASE WHEN a.tool_details_visibility = 'restricted'
        AND (t.issue_id IS NOT NULL OR t.chat_session_id IS NOT NULL)
        AND t.transcript_purged_at IS NULL THEN
        ARRAY(
            SELECT m.user_id FROM member m
            WHERE m.workspace_id = a.workspace_id AND m.role IN ('owner', 'admin')
            UNION
            SELECT a.owner_id WHERE a.owner_id IS NOT NULL
        )
    ELSE '{}'::uuid[] END::uuid[] AS tool_detail_readers
FROM agent_task_queue AS t
LEFT JOIN issue AS i ON i.id = t.issue_id
LEFT JOIN chat_session AS cs ON cs.id = t.chat_session_id
LEFT JOIN agent_runtime AS rt ON rt.id = t.runtime_id
LEFT JOIN agent AS a ON a.id = t.agent_id
WHERE t.id = $1;

-- name: CreateTaskMessages :many
-- The only writer of task_message: persists a whole daemon-reported batch in
-- ONE statement — therefore one round trip and, more importantly, one commit
-- instead of one per message. The commit, not the insert, is what this
-- statement spends its time on; the round trip is a bonus.
--
-- The commit is also asynchronous (synchronous_commit = off, see the
-- async_commit CTE): the statement returns once the commit record is written,
-- without waiting for it to reach durable storage. Every running task calls
-- this several times a second, and that durability wait — not CPU or I/O on
-- the rows — was most of its cost. The trade is that a database crash can
-- lose the most recent batches the server already acknowledged. That is
-- acceptable here: the transcript is a live log whose loss mode already
-- exists (a request the daemon gives up retrying drops its batch),
-- subscribers received the rows through realtime events either
-- way, and crash recovery still keeps each batch all-or-nothing and the table
-- consistent. Any later synchronous commit on the server flushes these with
-- it. The one decision that reads these rows is chat cancellation, which
-- treats a task with no rows as having produced nothing and restores the
-- user's input as a draft; a turn whose only output was lost in a crash
-- settles that way too, the same as when the daemon's report never arrives.
--
-- The rows arrive as parallel arrays rather than as one jsonb document, even
-- though a jsonb document is the tidier Go side. content and output routinely
-- carry tens of KB and occasionally megabytes, and wrapping them in JSON makes
-- the server escape every byte a second time and Postgres parse the whole
-- envelope back out — measured at 1.2x the old per-row insert at 128KB and
-- ~1.8x at 1MB, i.e. a regression on exactly the most expensive requests, which
-- are also the ones least likely to be batched. Native text[] elements are
-- length-prefixed by the wire protocol, so they cost neither pass.
--
-- NULLIF is what makes per-row NULL expressible through a non-nullable []string
-- (the Go type sqlc gives a text[] parameter): it reproduces, exactly, the
-- `pgtype.Text{Valid: x != ""}` mapping of the single-row insert this
-- replaced — empty string means SQL NULL. input is passed as text and cast here for the same
-- reason; it is the one column that genuinely has to be parsed as JSON, because
-- it is a jsonb column. created_at also rides this transport so an older daemon
-- can omit its event time and keep the database-time fallback. output_truncated
-- uses the same trick because it is a genuinely tri-state boolean (NULL = the
-- reporting daemon did not measure it), and a bool[] parameter becomes a Go
-- []bool, which has no way to spell the third state.
--
-- Callers MUST still run the Postgres text sanitizer first. A NUL anywhere in
-- the batch fails the whole statement (GH #7098) — that is inherent to batching
-- into one statement, not to the parameter shape.
--
-- Atomicity is a deliberate side effect, not just a speedup: the per-message
-- loop this replaces could persist part of a batch and then fail, leaving the
-- transcript with a prefix of the batch and no way to complete it. One
-- statement makes the batch all-or-nothing,
-- which buys consistency. Callers that supply a task-scoped idempotency key
-- derive a stable message UUID; the primary-key conflict below deduplicates
-- retries without changing the append-only behavior of legacy random IDs.
--
-- The ORDER BY is a contract, not decoration. A bare `INSERT ... RETURNING`
-- has no defined row order, and the caller republishes these rows as realtime
-- events in the order they arrive — the per-row loop this replaces implicitly
-- published in request order, so the ordering has to be restored explicitly or
-- subscribers can see a batch out of order. seq is assigned by the daemon and
-- increases within a batch, so it is the request order.
WITH async_commit AS (
    -- Transaction-local (is_local = true), so it ends with this statement's
    -- implicit transaction and never leaks onto the pooled connection; the
    -- commit reads it before transaction-local settings are reset. Setting it
    -- inside the statement keeps this a single round trip — SET LOCAL would
    -- need an explicit BEGIN / COMMIT around it. A SELECT CTE that nothing
    -- references is never evaluated, hence the join below. Do not run this query
    -- inside a larger transaction: the setting would apply to that
    -- transaction's other writes too.
    SELECT set_config('synchronous_commit', 'off', true)
), live_task AS (
    -- Nothing is written to a run whose log was cleared. FOR SHARE makes a
    -- batch and a purge (MarkTaskTranscriptPurged, PurgeChatSessionTaskContent,
    -- which update this row before deleting its log) take turns: a batch
    -- that started first commits before the purge's delete looks, and one
    -- that waits re-reads the row and finds it purged. It is also the lock the
    -- dropped task_id foreign key took for every inserted message (MUL-11577):
    -- it conflicts with deleting the task (DeleteTaskBatch), so a batch for a
    -- task being deleted waits and then writes nothing.
    SELECT t.id FROM agent_task_queue AS t
    WHERE t.id = sqlc.arg('task_id')::uuid
      AND t.transcript_purged_at IS NULL
    FOR SHARE
), incoming AS (
    -- Several single-argument unnest calls in one SELECT list expand in
    -- lockstep (PostgreSQL 10+ set-returning-function semantics), which is the
    -- same row-wise zip the multi-argument unnest(a, b, ...) form gives — but
    -- sqlc's analyzer only knows the single-argument signature, so this is the
    -- shape that survives code generation.
    SELECT
        unnest(sqlc.arg('ids')::uuid[]) AS id,
        unnest(sqlc.arg('seqs')::int4[]) AS seq,
        unnest(sqlc.arg('types')::text[]) AS type,
        unnest(sqlc.arg('tools')::text[]) AS tool,
        unnest(sqlc.arg('call_ids')::text[]) AS call_id,
        unnest(sqlc.arg('contents')::text[]) AS content,
        unnest(sqlc.arg('inputs')::text[]) AS input,
        unnest(sqlc.arg('outputs')::text[]) AS output,
        unnest(sqlc.arg('created_ats')::text[]) AS created_at,
        unnest(sqlc.arg('output_truncations')::text[]) AS output_truncated
), inserted AS (
    INSERT INTO task_message (id, task_id, seq, type, tool, content, input, output, created_at, output_truncated, call_id)
    SELECT
        m.id,
        sqlc.arg('task_id')::uuid,
        m.seq,
        m.type,
        NULLIF(m.tool, ''),
        NULLIF(m.content, ''),
        NULLIF(m.input, '')::jsonb,
        NULLIF(m.output, ''),
        COALESCE(NULLIF(m.created_at, '')::timestamptz, now()),
        NULLIF(m.output_truncated, '')::bool,
        NULLIF(m.call_id, '')
    FROM incoming AS m
    CROSS JOIN async_commit
    CROSS JOIN live_task
    ON CONFLICT (id) DO NOTHING
    RETURNING *
)
SELECT * FROM inserted ORDER BY seq ASC;

-- name: ListTaskMessages :many
SELECT * FROM task_message
WHERE task_id = $1
ORDER BY seq ASC;

-- name: ListTaskMessagesSince :many
SELECT * FROM task_message
WHERE task_id = $1 AND seq > $2
ORDER BY seq ASC;

-- name: ListTaskMessagesPage :many
-- Cursor-paginated transcript page, fetched newest-first and reversed by the
-- handler into chronological order. The open upper bound keeps the
-- (task_id, seq) index in the plan even when no cursor is supplied, and id is
-- the tie-breaker because seq is not unique. The column list matches
-- TaskMessage so the handler can convert each row directly.
SELECT id, task_id, seq, type, tool, content, input, output, created_at, output_truncated, call_id
FROM task_message
WHERE task_id = @task_id
  AND (seq, id) < (
    COALESCE(sqlc.narg('before_seq')::int4, 2147483647),
    COALESCE(sqlc.narg('before_id')::uuid, 'ffffffff-ffff-ffff-ffff-ffffffffffff'::uuid)
  )
ORDER BY seq DESC, id DESC
LIMIT @page_limit;

-- name: ListTaskMessagesPageAfter :many
-- Forward page for reconnect catch-up: oldest rows after the cursor first.
SELECT id, task_id, seq, type, tool, content, input, output, created_at, output_truncated, call_id
FROM task_message
WHERE task_id = @task_id
  AND (seq, id) > (@after_seq::int4, @after_id::uuid)
ORDER BY seq ASC, id ASC
LIMIT @page_limit;

-- name: GetTaskMessageForTask :one
-- One full message row for the transcript dialog's "show full message"
-- action. The page endpoint clips oversized rows to keep a page bounded; this
-- returns the complete stored row scoped to its task.
SELECT id, task_id, seq, type, tool, content, input, output, created_at, output_truncated, call_id
FROM task_message
WHERE task_id = $1 AND id = $2;

-- name: TaskMessagePageHasMore :one
-- One index probe per side for the page boundaries. The page response reports
-- both directions so a client can load older history or catch up newer rows.
SELECT
    EXISTS (
        SELECT 1 FROM task_message AS m
        WHERE m.task_id = @target_task_id
          AND (m.seq, m.id) < (@oldest_seq::int4, @oldest_id::uuid)
    ) AS has_more_before,
    EXISTS (
        SELECT 1 FROM task_message AS m
        WHERE m.task_id = @target_task_id
          AND (m.seq, m.id) > (@newest_seq::int4, @newest_id::uuid)
    ) AS has_more_after;

-- name: ListTaskProgressSince :many
-- The rows a WeCom bubble shows while a run works: tool calls, reasoning and
-- errors past the last seq the bubble has folded in. Read by the replica that
-- holds the bubble, which is how a step reported to any replica reaches it
-- without the step's text crossing the realtime relay. Only the columns the
-- bubble renders: output (a tool's result) is the block the bubble never
-- shows, and routinely the largest column in the table.
SELECT seq, type, tool, content, input FROM task_message
WHERE task_id = @task_id
  AND seq > @after_seq
  AND type IN ('tool_use', 'thinking', 'error')
ORDER BY seq ASC;

-- name: DeleteTaskMessages :execrows
DELETE FROM task_message
WHERE task_id = $1;

-- name: MarkTaskTranscriptPurged :one
-- Records an admin clearing a finished run's log and drops the run's final
-- output, which is the agent's last message and so part of that log. The rest
-- of result stays: it carries the reply comment id and process-cleanup flags
-- other paths read. The status guard keeps a run that is still writing its log
-- out of reach. Clearing again keeps who cleared first, and when.
UPDATE agent_task_queue
SET transcript_purged_at = COALESCE(transcript_purged_at, now()),
    transcript_purged_by = COALESCE(transcript_purged_by, sqlc.arg(purged_by)::uuid),
    result = CASE WHEN jsonb_typeof(result) = 'object' THEN result - 'output' END
WHERE id = @id AND status IN ('completed', 'failed', 'cancelled')
RETURNING *;

-- name: PurgeChatSessionTaskContent :many
-- A deleted chat's runs outlive it with chat_session_id cleared, which is what
-- task lists use to hide a private chat's result and error from everyone but
-- its creator. Clear them before the session goes. result keeps only the
-- process-cleanup flags the daemon paths read (task_cleanup.sql); everything
-- else in it (the reply, work directory, session, links) goes, and so do the
-- absolute work directories, which can carry the machine's account name and
-- only served resuming the deleted chat. Status, usage and attribution stay.
-- Recorded like an admin clearing a log.
--
-- This locks the run rows; delete their logs with DeleteTaskMessagesByTasks
-- in a later statement, so the delete sees any batch CreateTaskMessages
-- committed while this waited, and a batch arriving later finds the run
-- purged.
UPDATE agent_task_queue AS q
SET transcript_purged_at = COALESCE(q.transcript_purged_at, now()),
    transcript_purged_by = COALESCE(q.transcript_purged_by, sqlc.arg(purged_by)::uuid),
    result = (
        SELECT jsonb_object_agg(e.key, e.value)
        FROM jsonb_each(CASE WHEN jsonb_typeof(q.result) = 'object' THEN q.result ELSE '{}'::jsonb END) AS e
        WHERE e.key IN ('process_cleanup_pending', 'process_cleanup_capability', 'process_cleanup_confirmed', 'process_cleanup_check_until')
    ),
    error = NULL,
    work_dir = NULL,
    durable_work_dir = NULL
WHERE q.chat_session_id = sqlc.arg(chat_session_id)::uuid
RETURNING q.id;

-- name: DeleteTaskMessagesByTasks :exec
DELETE FROM task_message
WHERE task_id = ANY(sqlc.arg(task_ids)::uuid[]);

-- name: DropAutopilotRunOutput :exec
UPDATE autopilot_run
SET result = CASE WHEN jsonb_typeof(result) = 'object' THEN result - 'output' END
WHERE id = @id AND result IS NOT NULL;

-- name: ListTaskReplyFragments :many
-- Rebuild a Telegram placeholder without its progress when another replica
-- handles cancellation. Only prose leaves this query; tool/error rows mark
-- paragraph boundaries without loading arguments, results, or reasoning.
SELECT type, COALESCE(CASE WHEN type = 'text' THEN content END, '')::text AS content
FROM task_message
WHERE task_id = $1 AND type IN ('text', 'tool_use', 'error')
ORDER BY seq ASC;
