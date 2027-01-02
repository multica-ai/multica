-- Storage cleanup (MUL-11338). An attachment uploaded before the cutoff
-- qualifies in one of two ways. Chat files and captured source-context copies
-- never do.
--
-- 1. Its issue is done or closed. It belongs to its comment's issue when it
--    has a comment; one whose issue_id names another issue never qualifies,
--    and a comment attachment without an issue_id qualifies through its
--    comment. The built-in done and cancelled keys qualify on their own
--    because a workspace's status catalog is seeded lazily.
--    ListStorageCleanupCandidates, DeleteStorageCleanupBatch and
--    CountStorageCleanupRemaining apply this same rule; keep them in step.
-- 2. Nothing uses it (MUL-12548): no comment holds it and nothing in the
--    workspace mentions it, such as an upload whose comment was never posted
--    or a file edited out of a description. Docs images and avatars have no
--    owner either, so having none is not enough. ListUnboundAttachments finds
--    the ones to ask about and ListReferencedAttachments says which are in
--    use; the handler passes the rest as unused_ids.
--
-- The preview pins which of the two each attachment qualified by, and only that
-- one is asked again when it is deleted: a file shown as unused is not deleted
-- because its issue has closed since, when something may use it by now.

-- name: ListStorageCleanupCandidates :many
-- Everything that qualifies now, for a preview to pin, with the owner columns
-- it pins, and summarize.
SELECT a.id, a.size_bytes, a.created_at, a.issue_id, a.comment_id,
       COALESCE(c.issue_id, a.issue_id)::uuid AS owner_issue_id
FROM attachment a
LEFT JOIN comment c ON c.id = a.comment_id AND c.workspace_id = a.workspace_id
WHERE a.workspace_id = sqlc.arg(workspace_id)
  AND a.created_at < sqlc.arg(created_before)
  AND a.source_context_id IS NULL
  AND a.chat_session_id IS NULL
  AND a.chat_message_id IS NULL
  AND (a.comment_id IS NULL OR c.id IS NOT NULL)
  AND (a.issue_id IS NULL OR c.id IS NULL OR c.issue_id = a.issue_id)
  AND EXISTS (
    SELECT 1
    FROM issue i
    LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
    WHERE i.id = COALESCE(c.issue_id, a.issue_id)
      AND i.workspace_id = sqlc.arg(workspace_id)
      AND (i.status IN ('done', 'cancelled') OR s.category IN ('done', 'closed'))
  );

-- name: ListUnboundAttachments :many
-- Attachments no comment, chat, run or source context holds, so only a mention
-- can put them in use. issue_id may be set: an upload names its issue before
-- the comment is posted, and keeps it after being edited out. A file whose
-- stored name lacks its own id (older uploads, channel media) could be
-- mentioned by an address that does not identify it, so it is left out.
SELECT a.id, a.size_bytes, a.created_at, a.issue_id, a.comment_id
FROM attachment a
WHERE a.workspace_id = sqlc.arg(workspace_id)
  AND a.created_at < sqlc.arg(created_before)
  AND a.comment_id IS NULL
  AND a.chat_session_id IS NULL
  AND a.chat_message_id IS NULL
  AND a.task_id IS NULL
  AND a.source_context_id IS NULL
  AND strpos(lower(a.url), a.id::text) > 0;

-- name: ListReferencedAttachments :many
-- Which of attachment_ids the workspace still mentions. Every form of link,
-- the download path, the stored address and an avatar URL, carries the
-- attachment's id, so any mention of the id counts, linked or not. The id may
-- be written without its hyphens, which the download path accepts too.
--
-- One pass over the workspace's text, however many ids are asked about. The
-- ids are a subquery, which is hashed: "= ANY" of a parameter would compare
-- every mention with each id in turn.
--
-- Each source is one line, "SELECT concat_ws(' ', <columns>) FROM <table>",
-- which TestStorageCleanupCoversEveryContentColumn reads: a new column people
-- or agents write content into must be added here or excluded there.
WITH body AS (
  SELECT concat_ws(' ', issue.description, issue.properties, issue.metadata, issue.acceptance_criteria, issue.context_refs) AS content FROM issue WHERE issue.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', comment.content, comment.question, comment.question_answer) FROM comment WHERE comment.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', task_comment_delivery.draft) FROM task_comment_delivery WHERE task_comment_delivery.workspace_id = sqlc.arg(workspace_id) AND task_comment_delivery.draft IS NOT NULL
  UNION ALL SELECT concat_ws(' ', chat_message.content, chat_message.quick_actions) FROM chat_message JOIN chat_session cs ON cs.id = chat_message.chat_session_id WHERE cs.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', chat_draft_restore.content) FROM chat_draft_restore JOIN chat_session cs ON cs.id = chat_draft_restore.chat_session_id WHERE cs.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', agent_builder_draft.draft) FROM agent_builder_draft JOIN chat_session cs ON cs.id = agent_builder_draft.chat_session_id WHERE cs.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', doc.content) FROM doc WHERE doc.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', doc_version.content, doc_version.message) FROM doc_version WHERE doc_version.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', doc_comment.content) FROM doc_comment WHERE doc_comment.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', project.icon, project.description, project.checkin_instructions, project.checkin_last_note) FROM project WHERE project.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', project_member_chat.checkin_instructions, project_member_chat.checkin_last_note) FROM project_member_chat WHERE project_member_chat.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', project_resource.resource_ref) FROM project_resource WHERE project_resource.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', project_channel_post.body) FROM project_channel_post WHERE project_channel_post.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', agent.avatar_url, agent.description, agent.instructions, agent.conversation_starters) FROM agent WHERE agent.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', agent_instruction_change.base_instructions, agent_instruction_change.instructions) FROM agent_instruction_change WHERE agent_instruction_change.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', squad.avatar_url, squad.description, squad.instructions) FROM squad WHERE squad.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', skill.description, skill.content, skill.config) FROM skill WHERE skill.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', skill_file.content) FROM skill_file JOIN skill sk ON sk.id = skill_file.skill_id WHERE sk.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', skill_version.description, skill_version.content, skill_version.files) FROM skill_version JOIN skill sk ON sk.id = skill_version.skill_id WHERE sk.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', quick_action.description, quick_action.prompt) FROM quick_action WHERE quick_action.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', autopilot.description) FROM autopilot WHERE autopilot.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', issue_workflow.description, issue_workflow.steps) FROM issue_workflow WHERE issue_workflow.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', issue_wakeup.instruction) FROM issue_wakeup WHERE issue_wakeup.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', chat_wakeup.instruction, chat_wakeup.last_check_note) FROM chat_wakeup WHERE chat_wakeup.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', app_action_request.summary, app_action_request.arguments, app_action_request.approved_arguments) FROM app_action_request WHERE app_action_request.workspace_id = sqlc.arg(workspace_id)
  -- What a run was handed, until it ends: it reads this when it is claimed. A
  -- run that has not ended always has a runtime, and one of its own workspace;
  -- idx_agent_task_queue_runtime_unfinished holds just those runs, by runtime.
  UNION ALL SELECT concat_ws(' ', agent_task_queue.handoff_note, agent_task_queue.context, agent_task_queue.trigger_summary, agent_task_queue.issue_snapshot, autopilot_run.trigger_payload) FROM agent_task_queue JOIN agent_runtime ar ON ar.id = agent_task_queue.runtime_id LEFT JOIN autopilot_run ON autopilot_run.id = agent_task_queue.autopilot_run_id WHERE ar.workspace_id = sqlc.arg(workspace_id) AND agent_task_queue.completed_at IS NULL
  -- The request of a quick create that failed, which can be submitted again.
  UNION ALL SELECT concat_ws(' ', inbox_item.details) FROM inbox_item WHERE inbox_item.workspace_id = sqlc.arg(workspace_id) AND inbox_item.type IN ('quick_create_failed', 'quick_create_unconfirmed')
  UNION ALL SELECT concat_ws(' ', feedback.message, feedback.metadata) FROM feedback WHERE feedback.workspace_id = sqlc.arg(workspace_id)
  UNION ALL SELECT concat_ws(' ', workspace.avatar_url, workspace.description, workspace.context, workspace.settings) FROM workspace WHERE workspace.id = sqlc.arg(workspace_id)
  -- A person's avatar outlives their membership, so go by who uploaded it too.
  UNION ALL SELECT concat_ws(' ', "user".avatar_url, "user".profile_description) FROM "user" WHERE "user".id IN (
    SELECT m.user_id FROM member m WHERE m.workspace_id = sqlc.arg(workspace_id)
    UNION SELECT a.uploader_id FROM attachment a WHERE a.id = ANY(sqlc.arg(attachment_ids)::uuid[]) AND a.uploader_type = 'member'
  )
), mentioned AS (
  SELECT DISTINCT lower(m.match[1])::uuid AS id
  FROM body
  CROSS JOIN LATERAL regexp_matches(body.content, '[0-9a-f]{8}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{4}-?[0-9a-f]{12}', 'gi') AS m(match)
)
SELECT mentioned.id::uuid AS id FROM mentioned
WHERE mentioned.id IN (SELECT unnest(sqlc.arg(attachment_ids)::uuid[]));

-- name: CreateStorageCleanupPreview :execrows
-- Takes the workspace write fence (see LockWorkspaceForDelete): a preview
-- racing workspace deletion writes nothing, and the caller reports no
-- preview. Run in the transaction that then adds its attachments, so the
-- fence holds for those too.
INSERT INTO storage_cleanup_preview (workspace_id, id, created_by, created_at)
SELECT sqlc.arg(workspace_id), sqlc.arg(id), sqlc.arg(created_by), sqlc.arg(created_at)
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = sqlc.arg(workspace_id) FOR KEY SHARE);

-- name: AddStorageCleanupPreviewAttachments :exec
-- The arrays are parallel: one entry per attachment, with the issue_id and
-- comment_id it has now (NULL for none) and whether it is listed because
-- nothing uses it rather than for its closed issue.
INSERT INTO storage_cleanup_preview_attachment (workspace_id, preview_id, attachment_id, issue_id, comment_id, unused)
SELECT sqlc.arg(workspace_id), sqlc.arg(preview_id),
       unnest(sqlc.arg(attachment_ids)::uuid[]),
       unnest(sqlc.arg(issue_ids)::uuid[]),
       unnest(sqlc.arg(comment_ids)::uuid[]),
       unnest(sqlc.arg(unused)::boolean[])
WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = sqlc.arg(workspace_id) FOR KEY SHARE);

-- name: DeleteExpiredStorageCleanupPreviews :exec
-- Runs on every preview, whatever the workspace, so it must not read the
-- previews that are still valid. It takes the 20 oldest expired ones from
-- idx_storage_cleanup_preview_created_at and deletes them by ctid, which is
-- stable because the subquery locks them; joining back on the primary key let
-- the planner scan the table instead. Each preview adds one row, so batches of
-- 20 clear any backlog. A preview left for a later batch cannot be run: the
-- cleanup checks its age. Attachments go by primary key.
--
-- Previews first, then their attachments: the order workspace deletion
-- takes them in. SKIP LOCKED leaves a preview another transaction holds —
-- a workspace being deleted, or another expiry — to that transaction, so
-- expiry never waits on one and two writers cannot lock previews in
-- opposite orders.
WITH expired AS (
  DELETE FROM storage_cleanup_preview p
  WHERE p.ctid = ANY(ARRAY(
    SELECT e.ctid
    FROM storage_cleanup_preview e
    WHERE e.created_at < sqlc.arg(expired_before)
    ORDER BY e.created_at
    LIMIT 20
    FOR UPDATE SKIP LOCKED
  ))
  RETURNING p.workspace_id, p.id
)
DELETE FROM storage_cleanup_preview_attachment pa
USING expired
WHERE pa.workspace_id = expired.workspace_id AND pa.preview_id = expired.id;

-- name: GetStorageCleanupPreviewTime :one
SELECT created_at FROM storage_cleanup_preview
WHERE workspace_id = sqlc.arg(workspace_id) AND id = sqlc.arg(id);

-- name: ListPinnedUnusedAttachments :many
-- The attachments a preview listed because nothing used them, for a run to ask
-- ListReferencedAttachments about again.
SELECT a.id
FROM storage_cleanup_preview_attachment pa
JOIN attachment a ON a.id = pa.attachment_id AND a.workspace_id = pa.workspace_id
WHERE pa.workspace_id = sqlc.arg(workspace_id)
  AND pa.preview_id = sqlc.arg(preview_id)
  AND pa.unused
  AND a.created_at < sqlc.arg(created_before);

-- name: DeleteStorageCleanupBatch :many
-- Deletes up to batch_size attachments of the preview's pinned set that were
-- uploaded before created_before, still have the issue_id and comment_id
-- pinned with them, and still qualify now the way they did then: one whose
-- issue was reopened, that something has started using, or that moved to
-- another owner (even another closed issue), since the preview stays.
-- unused_ids are the ones pinned as unused that the caller has just found
-- still unused. Nothing outside the pinned set is ever deleted.
--
-- It locks only attachment rows, never their issue or comment, and SKIP
-- LOCKED means it never waits on one either: a row another writer holds is
-- left for that writer, so this cannot close a lock cycle with the
-- owner-first paths. CountStorageCleanupRemaining reports what it skipped.
-- owner_issue_id is the issue the attachment belonged to, through its
-- comment when it named no issue itself.
WITH pinned AS (
  SELECT pa.attachment_id, pa.issue_id, pa.comment_id, pa.unused
  FROM storage_cleanup_preview_attachment pa
  WHERE pa.workspace_id = sqlc.arg(workspace_id) AND pa.preview_id = sqlc.arg(preview_id)
), picked AS (
  SELECT a.id
  FROM pinned
  JOIN attachment a ON a.id = pinned.attachment_id
  LEFT JOIN comment c ON c.id = a.comment_id AND c.workspace_id = a.workspace_id
  WHERE a.workspace_id = sqlc.arg(workspace_id)
    AND a.issue_id IS NOT DISTINCT FROM pinned.issue_id
    AND a.comment_id IS NOT DISTINCT FROM pinned.comment_id
    AND a.created_at < sqlc.arg(created_before)
    AND a.source_context_id IS NULL
    AND a.chat_session_id IS NULL
    AND a.chat_message_id IS NULL
    AND (a.comment_id IS NULL OR c.id IS NOT NULL)
    AND (a.issue_id IS NULL OR c.id IS NULL OR c.issue_id = a.issue_id)
    AND ((pinned.unused AND a.id IN (SELECT unnest(sqlc.arg(unused_ids)::uuid[])) AND a.comment_id IS NULL AND a.task_id IS NULL) OR (NOT pinned.unused AND EXISTS (
      SELECT 1
      FROM issue i
      LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
      WHERE i.id = COALESCE(c.issue_id, a.issue_id)
        AND i.workspace_id = sqlc.arg(workspace_id)
        AND (i.status IN ('done', 'cancelled') OR s.category IN ('done', 'closed'))
    )))
  LIMIT sqlc.arg(batch_size)
  FOR UPDATE OF a SKIP LOCKED
)
DELETE FROM attachment
WHERE attachment.workspace_id = sqlc.arg(workspace_id)
  AND attachment.id IN (SELECT id FROM picked)
RETURNING attachment.url, attachment.size_bytes, attachment.comment_id,
  COALESCE(attachment.issue_id, (
    SELECT oc.issue_id FROM comment oc
    WHERE oc.id = attachment.comment_id AND oc.workspace_id = attachment.workspace_id
  ))::uuid AS owner_issue_id;

-- name: CountStorageCleanupRemaining :one
-- What DeleteStorageCleanupBatch would still delete for the same arguments.
WITH pinned AS (
  SELECT pa.attachment_id, pa.issue_id, pa.comment_id, pa.unused
  FROM storage_cleanup_preview_attachment pa
  WHERE pa.workspace_id = sqlc.arg(workspace_id) AND pa.preview_id = sqlc.arg(preview_id)
)
SELECT COUNT(*)::bigint
FROM pinned
JOIN attachment a ON a.id = pinned.attachment_id
LEFT JOIN comment c ON c.id = a.comment_id AND c.workspace_id = a.workspace_id
WHERE a.workspace_id = sqlc.arg(workspace_id)
  AND a.issue_id IS NOT DISTINCT FROM pinned.issue_id
  AND a.comment_id IS NOT DISTINCT FROM pinned.comment_id
  AND a.created_at < sqlc.arg(created_before)
  AND a.source_context_id IS NULL
  AND a.chat_session_id IS NULL
  AND a.chat_message_id IS NULL
  AND (a.comment_id IS NULL OR c.id IS NOT NULL)
  AND (a.issue_id IS NULL OR c.id IS NULL OR c.issue_id = a.issue_id)
  AND ((pinned.unused AND a.id IN (SELECT unnest(sqlc.arg(unused_ids)::uuid[])) AND a.comment_id IS NULL AND a.task_id IS NULL) OR (NOT pinned.unused AND EXISTS (
    SELECT 1
    FROM issue i
    LEFT JOIN issue_status s ON s.workspace_id = i.workspace_id AND s.key = i.status
    WHERE i.id = COALESCE(c.issue_id, a.issue_id)
      AND i.workspace_id = sqlc.arg(workspace_id)
      AND (i.status IN ('done', 'cancelled') OR s.category IN ('done', 'closed'))
  )));

-- name: LockIssuesForRevisionBump :many
-- Storage cleanup bumps the revisions of the issues it removed attachments
-- from, after the delete committed and with no attachment lock held. Rows are
-- locked in id order so two such writers cannot deadlock each other.
SELECT id FROM issue
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(issue_ids)::uuid[])
ORDER BY id
FOR NO KEY UPDATE;

-- name: BumpIssueRevisions :many
UPDATE issue
SET revision = revision + 1
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(issue_ids)::uuid[])
RETURNING id, revision;

-- name: LockCommentsForRevisionBump :many
-- After the issues, in the issue -> comment order every owner-first path uses.
SELECT id FROM comment
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(comment_ids)::uuid[])
ORDER BY id
FOR NO KEY UPDATE;

-- name: BumpCommentRevisions :many
UPDATE comment
SET revision = revision + 1
WHERE workspace_id = sqlc.arg(workspace_id)
  AND id = ANY(sqlc.arg(comment_ids)::uuid[])
RETURNING *;
