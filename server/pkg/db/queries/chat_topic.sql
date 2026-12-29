-- name: LockChatSessionForTopicWrite :one
-- First statement of every transaction that moves rows between topics (merge,
-- message move). FOR NO KEY UPDATE, like LockChatSessionForEnqueue: it
-- serializes against the terminal task paths, which lock this row FOR UPDATE
-- before they write a turn's reply and resume pointer, while inbound messages
-- keep flowing. Returns the whole row so the caller re-checks status under it.
SELECT * FROM chat_session
WHERE id = $1
FOR NO KEY UPDATE;

-- name: AllocateChatTopicNumber :one
-- Hands out the next per-chat topic number. The row lock this UPDATE takes
-- also serializes concurrent topic creation in one chat.
UPDATE chat_session
SET topic_seq = topic_seq + 1
WHERE id = $1
RETURNING topic_seq;

-- name: CreateChatTopic :one
INSERT INTO chat_topic (
    id, workspace_id, chat_session_id, number, title, created_by_type, created_by_id
) VALUES (
    @id, @workspace_id, @chat_session_id, @number, @title, @created_by_type, sqlc.narg(created_by_id)
)
RETURNING *;

-- name: GetChatTopic :one
SELECT * FROM chat_topic WHERE id = $1;

-- name: GetChatTopicInSession :one
SELECT * FROM chat_topic
WHERE id = @id AND chat_session_id = @chat_session_id;

-- name: GetChatTopicByNumber :one
SELECT * FROM chat_topic
WHERE chat_session_id = @chat_session_id AND number = @number;

-- name: LockChatTopic :one
-- Note writes take this lock and nothing after it but the note rows, so it is
-- always the last lock in any transaction that holds it.
SELECT * FROM chat_topic
WHERE id = $1
FOR UPDATE;

-- name: CountOpenChatTopicsForSession :one
SELECT count(*) FROM chat_topic
WHERE chat_session_id = $1 AND status = 'open';

-- name: ChatSessionHasTopics :one
SELECT EXISTS (
    SELECT 1 FROM chat_topic WHERE chat_session_id = $1
) AS has_topics;

-- name: ListChatTopicsForSession :many
-- A chat's topics with the two note-derived fields the list shows: the note's
-- status line and its unanswered-question count. Open topics with open
-- questions come first, then the most recently active.
SELECT
    t.*,
    COALESCE(n.body->>'status', '')::text AS status_line,
    oq.open_question_count
FROM chat_topic AS t
LEFT JOIN chat_topic_note AS n ON n.topic_id = t.id
CROSS JOIN LATERAL (
    SELECT count(*)::int AS open_question_count
    FROM jsonb_array_elements(COALESCE(n.body->'open_questions', '[]'::jsonb)) AS q
    WHERE COALESCE(q->>'answered_at', '') = ''
) AS oq
WHERE t.chat_session_id = @chat_session_id
  AND t.status = ANY(@statuses::text[])
ORDER BY
    (t.status = 'open' AND oq.open_question_count > 0) DESC,
    t.last_activity_at DESC,
    t.number DESC
LIMIT @row_limit;

-- name: GetChatTopicView :one
-- One topic with the same note-derived fields ListChatTopicsForSession returns.
SELECT
    t.*,
    COALESCE(n.body->>'status', '')::text AS status_line,
    oq.open_question_count
FROM chat_topic AS t
LEFT JOIN chat_topic_note AS n ON n.topic_id = t.id
CROSS JOIN LATERAL (
    SELECT count(*)::int AS open_question_count
    FROM jsonb_array_elements(COALESCE(n.body->'open_questions', '[]'::jsonb)) AS q
    WHERE COALESCE(q->>'answered_at', '') = ''
) AS oq
WHERE t.id = $1;

-- name: UpdateChatTopic :one
-- Renames, closes or reopens a topic. A merged topic is final.
UPDATE chat_topic
SET title = COALESCE(sqlc.narg(title)::text, title),
    status = COALESCE(sqlc.narg(status)::text, status),
    updated_at = now()
WHERE id = @id AND status <> 'merged'
RETURNING *;

-- name: TouchChatTopicActivity :exec
UPDATE chat_topic SET last_activity_at = now()
WHERE id = $1;

-- name: MarkChatTopicMerged :one
-- The source of a merge: it keeps its number, which resolves to the target
-- from now on, and drops its agent session.
UPDATE chat_topic
SET status = 'merged',
    merged_into_id = @merged_into_id,
    session_id = NULL,
    runtime_id = NULL,
    last_context_tokens = NULL,
    base_context_tokens = NULL,
    updated_at = now()
WHERE id = @id AND status <> 'merged'
RETURNING *;

-- name: RepointMergedChatTopics :exec
-- Topics merged into the source earlier follow it to the target, so a merged
-- topic is always one step from a live one.
UPDATE chat_topic
SET merged_into_id = @merged_into_id, updated_at = now()
WHERE merged_into_id = @source_id;

-- name: MoveChatTopicMessages :exec
UPDATE chat_message
SET topic_id = @target_id
WHERE chat_session_id = @chat_session_id AND topic_id = @source_id;

-- name: MoveChatTopicWakeups :exec
UPDATE chat_wakeup
SET topic_id = @target_id, updated_at = now()
WHERE chat_session_id = @chat_session_id AND topic_id = @source_id;

-- name: MoveQueuedChatTopicTasks :exec
-- Only turns no daemon has claimed move; a running or finished turn keeps the
-- topic it ran under.
UPDATE agent_task_queue
SET chat_topic_id = @target_id
WHERE chat_topic_id = @source_id
  AND status IN ('queued', 'deferred');

-- name: SetQueuedChatTaskTopic :execrows
UPDATE agent_task_queue
SET chat_topic_id = sqlc.narg(chat_topic_id)
WHERE id = @id
  AND chat_session_id = @chat_session_id
  AND status IN ('queued', 'deferred');

-- name: SetChatMessageTopic :one
UPDATE chat_message
SET topic_id = sqlc.narg(topic_id),
    topic_filed_by = sqlc.narg(topic_filed_by)
WHERE id = @id AND chat_session_id = @chat_session_id
RETURNING *;

-- name: GetLatestChatMessageTopic :one
-- The topic of the chat's most recent visible message, and that topic's status,
-- for the filing fallback.
SELECT m.topic_id, COALESCE(t.status, '')::text AS topic_status
FROM chat_message AS m
LEFT JOIN chat_topic AS t ON t.id = m.topic_id
WHERE m.chat_session_id = $1
  AND m.message_kind <> 'channel_command'
ORDER BY m.created_at DESC, m.id DESC
LIMIT 1;

-- name: ListRecentChatTopicMessages :many
-- A topic's newest visible messages, for seeding a fresh topic session. The
-- turn's own input is excluded; it is already the prompt's user message.
SELECT * FROM chat_message
WHERE chat_session_id = @chat_session_id
  AND topic_id = @topic_id
  AND message_kind = 'message'
  AND (sqlc.narg(exclude_task_id)::uuid IS NULL OR task_id IS DISTINCT FROM sqlc.narg(exclude_task_id)::uuid)
ORDER BY created_at DESC, id DESC
LIMIT @row_limit;

-- name: UpdateChatTopicSession :exec
-- The topic twin of UpdateChatSessionSession: empty inputs keep the stored
-- pointer. A turn that measured its model calls records its last call as the
-- session's size; its first call becomes the session's base when the session
-- has none yet (it was started fresh) or the turn left its session for a new
-- one. A turn without measurements leaves both figures as they were.
UPDATE chat_topic AS topic
SET session_id = COALESCE(sqlc.narg('session_id'), topic.session_id),
    work_dir = COALESCE(sqlc.narg('work_dir'), topic.work_dir),
    runtime_id = COALESCE(sqlc.narg('runtime_id'), topic.runtime_id),
    last_context_tokens = COALESCE(sqlc.narg('last_call_context_tokens')::int, topic.last_context_tokens),
    base_context_tokens = CASE
        WHEN sqlc.narg('first_call_context_tokens')::int IS NULL THEN topic.base_context_tokens
        WHEN topic.base_context_tokens IS NULL OR sqlc.arg('fresh_session')::bool THEN sqlc.narg('first_call_context_tokens')::int
        ELSE topic.base_context_tokens
    END
WHERE topic.id = sqlc.arg('id')
  -- A merged topic dropped its session; a turn still running in it must not
  -- pin one again.
  AND topic.status <> 'merged';

-- name: ClearChatTopicSessionIfMatches :exec
-- The topic twin of ClearChatSessionSessionIfMatches, with the same guard: a
-- newer pointer written by a concurrent turn does not match and survives.
UPDATE chat_topic
SET session_id = NULL,
    runtime_id = NULL
WHERE id = sqlc.arg('id')
  AND session_id = sqlc.arg('session_id')
  AND runtime_id = sqlc.arg('runtime_id');

-- name: AdvanceCancelledChatTopicPointer :exec
-- The topic twin of AdvanceCancelledChatSessionPointer: a cancelled topic turn
-- that recorded a session moves its topic's pointer there, unless a newer turn
-- of the same topic already recorded one.
UPDATE chat_topic AS topic
SET session_id = t.session_id,
    runtime_id = t.runtime_id,
    work_dir   = COALESCE(t.work_dir, topic.work_dir)
FROM agent_task_queue AS t
WHERE t.id = sqlc.arg('task_id')
  AND t.chat_topic_id = topic.id
  AND topic.status <> 'merged'
  AND t.status = 'cancelled'
  AND t.session_id IS NOT NULL
  AND t.runtime_id IS NOT NULL
  AND NOT EXISTS (
      SELECT 1 FROM agent_task_queue AS newer
      WHERE newer.chat_topic_id = t.chat_topic_id
        AND newer.id <> t.id
        AND newer.session_id IS NOT NULL
        AND newer.created_at > t.created_at
  );

-- name: MarkChatTopicFreshSession :exec
-- A topic turn that starts a fresh session clears the measured sizes, so the
-- turn's own first call becomes the new session's base. A restart (the budget
-- was passed) also drops the old pointer and records when, so neither the
-- pointer nor the last-session fallback resumes it again.
UPDATE chat_topic
SET last_context_tokens = NULL,
    base_context_tokens = NULL,
    restarted_at = CASE WHEN @restarted::bool THEN now() ELSE restarted_at END,
    session_id = CASE WHEN @restarted::bool THEN NULL ELSE session_id END,
    runtime_id = CASE WHEN @restarted::bool THEN NULL ELSE runtime_id END
WHERE id = @id;

-- name: GetChatTopicNote :one
SELECT * FROM chat_topic_note WHERE topic_id = $1;

-- name: UpsertChatTopicNote :one
-- Callers hold LockChatTopic and have compared base_revision first.
INSERT INTO chat_topic_note (topic_id, revision, body, updated_by_type, updated_by_id, updated_at)
VALUES (@topic_id, @revision, @body, @updated_by_type, sqlc.narg(updated_by_id), now())
ON CONFLICT (topic_id) DO UPDATE
SET revision = EXCLUDED.revision,
    body = EXCLUDED.body,
    updated_by_type = EXCLUDED.updated_by_type,
    updated_by_id = EXCLUDED.updated_by_id,
    updated_at = EXCLUDED.updated_at
RETURNING *;

-- name: CreateChatTopicNoteRevision :exec
INSERT INTO chat_topic_note_revision (id, topic_id, revision, body, updated_by_type, updated_by_id)
VALUES (@id, @topic_id, @revision, @body, @updated_by_type, sqlc.narg(updated_by_id));

-- name: PruneChatTopicNoteRevisions :exec
-- Keeps only the newest revisions of one topic: the caller passes the oldest
-- revision number to keep.
DELETE FROM chat_topic_note_revision
WHERE topic_id = @topic_id
  AND revision < @oldest_kept_revision::int;

-- name: ListChatTopicNoteRevisions :many
SELECT * FROM chat_topic_note_revision
WHERE topic_id = @topic_id
ORDER BY revision DESC
LIMIT @row_limit;

-- name: TouchChatTopicAfterNoteWrite :exec
UPDATE chat_topic
SET updated_at = now(), last_activity_at = now()
WHERE id = $1;

-- name: UpdateChatSessionTopicContextBudget :one
UPDATE chat_session
SET topic_context_budget = sqlc.narg(topic_context_budget),
    updated_at = now()
WHERE id = @id AND workspace_id = @workspace_id
RETURNING *;

-- name: DeleteChatTopicsBySession :exec
-- chat_topic and its note tables carry no foreign keys; DeleteChatSession
-- removes them in its transaction, while it holds the session lock.
WITH session_topics AS MATERIALIZED (
    SELECT id FROM chat_topic WHERE chat_session_id = $1
),
deleted_revisions AS (
    DELETE FROM chat_topic_note_revision
    WHERE topic_id IN (SELECT id FROM session_topics)
),
deleted_notes AS (
    DELETE FROM chat_topic_note
    WHERE topic_id IN (SELECT id FROM session_topics)
)
DELETE FROM chat_topic AS topic WHERE topic.chat_session_id = $1;

-- name: DeleteChatTopicsBySystemRuntimeAgents :exec
-- System agents' sessions cascade away with the agents on runtime teardown;
-- their topics go first, while the join can still find them.
WITH session_topics AS MATERIALIZED (
    SELECT topic.id FROM chat_topic AS topic
    JOIN chat_session AS cs ON cs.id = topic.chat_session_id
    JOIN agent AS a ON a.id = cs.agent_id
    WHERE a.runtime_id = $1 AND a.kind = 'system'
),
deleted_revisions AS (
    DELETE FROM chat_topic_note_revision
    WHERE topic_id IN (SELECT id FROM session_topics)
),
deleted_notes AS (
    DELETE FROM chat_topic_note
    WHERE topic_id IN (SELECT id FROM session_topics)
)
DELETE FROM chat_topic AS topic WHERE topic.id IN (SELECT id FROM session_topics);
