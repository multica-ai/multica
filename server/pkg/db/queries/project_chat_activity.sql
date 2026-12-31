-- name: ListProjectChatActivity :many
-- A notification identifies one already-existing private session. Never infer
-- the recipient from project.creator_id or the shared check-in binding.
SELECT p.id AS project_id, p.title, cs.id AS session_id,
       latest.id AS message_id, (latest.failure_reason IS NOT NULL)::boolean AS failed,
       COALESCE(latest.any_failure, false)::boolean AS unread_failure,
       (p.archived_at IS NOT NULL)::boolean AS archived
FROM chat_session cs
JOIN project p ON p.id = cs.project_id AND p.workspace_id = cs.workspace_id
JOIN agent a ON a.id = cs.agent_id AND a.workspace_id = cs.workspace_id
JOIN member u ON u.user_id = cs.creator_id AND u.workspace_id = cs.workspace_id
LEFT JOIN LATERAL (
    -- A banner describes the latest message; a badge covers every unread one.
    SELECT m.id, m.failure_reason, bool_or(m.failure_reason IS NOT NULL) OVER () AS any_failure
    FROM chat_message m
    WHERE m.chat_session_id = cs.id AND m.role = 'assistant'
      AND m.created_at > cs.last_read_at AND m.message_kind = 'message'
    ORDER BY m.created_at DESC, m.id DESC LIMIT 1
) latest ON true
WHERE cs.workspace_id = @workspace_id AND cs.creator_id = @creator_id
  AND cs.is_project_main AND NOT cs.is_project_channel AND cs.status = 'active'
  -- The session is its owner's current chat with their current lead: on the
  -- project row for the original chat, on project_member_chat for every other
  -- member's (MUL-12129).
  AND ((p.chat_session_id = cs.id AND p.lead_agent_id = a.id) OR EXISTS (
      SELECT 1 FROM project_member_chat mc
      WHERE mc.chat_session_id = cs.id AND mc.project_id = p.id AND mc.lead_agent_id = a.id
  ))
  AND a.archived_at IS NULL AND u.role <> 'guest'
  AND (a.owner_id = u.user_id OR (a.permission_mode = 'public_to' AND EXISTS (
      SELECT 1 FROM agent_invocation_target t WHERE t.agent_id = a.id
      AND (t.target_type = 'workspace' OR (t.target_type = 'member' AND t.target_id = u.user_id))
  )))
  AND (p.visibility <> 'private' OR (
      EXISTS (SELECT 1 FROM project_member pm WHERE pm.project_id = p.id AND pm.user_id = u.user_id)
      AND EXISTS (SELECT 1 FROM project_member pm WHERE pm.project_id = p.id AND pm.user_id = a.owner_id)
  ))
  AND CASE WHEN sqlc.narg(target_session)::uuid IS NULL
      THEN p.archived_at IS NULL AND latest.id IS NOT NULL
      ELSE cs.id = sqlc.narg(target_session)::uuid END;

-- name: MarkProjectChatReadThrough :execrows
-- Never acknowledge a reply that arrived while the request was in flight.
UPDATE chat_session cs SET last_read_at = m.created_at
FROM chat_message m
WHERE cs.id = @session_id AND cs.creator_id = @creator_id AND cs.workspace_id = @workspace_id
  AND cs.is_project_main AND cs.status = 'active'
  AND m.id = @message_id AND m.chat_session_id = cs.id
  AND m.role = 'assistant' AND m.created_at > cs.last_read_at;
