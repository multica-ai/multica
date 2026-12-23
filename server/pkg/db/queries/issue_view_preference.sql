-- name: GetIssueViewPreference :one
SELECT * FROM issue_view_preference
WHERE workspace_id = $1 AND user_id = $2 AND scope_type = $3 AND scope_id = $4;

-- name: UpsertIssueViewPreference :one
-- With changed_keys, only those top-level keys are taken from the new document
-- (one missing there is removed), so two tabs changing different settings both
-- keep theirs. Without it the whole document is replaced.
INSERT INTO issue_view_preference (workspace_id, user_id, scope_type, scope_id, prefs)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (workspace_id, user_id, scope_type, scope_id)
DO UPDATE SET
    prefs = CASE
        WHEN sqlc.narg('changed_keys')::text[] IS NULL THEN EXCLUDED.prefs
        ELSE (issue_view_preference.prefs - sqlc.narg('changed_keys')::text[]) || COALESCE(
            (SELECT jsonb_object_agg(doc.key, doc.value)
             FROM jsonb_each(EXCLUDED.prefs) AS doc(key, value)
             WHERE doc.key = ANY(sqlc.narg('changed_keys')::text[])),
            '{}'::jsonb)
    END,
    updated_at = now()
RETURNING *;

-- name: RecentSidebarProjects :many
-- A move invalidates earlier evidence about which project the issue belonged
-- to. Status, assignment and team activity are never participation signals.
WITH issue_actions AS (
    SELECT i.id AS issue_id, i.created_at AS acted FROM issue i
    WHERE i.workspace_id = @ws AND i.creator_type = 'member' AND i.creator_id = @viewer
      AND (i.origin_type IS NULL OR i.origin_type = 'quick_create')
      AND i.created_at >= now() - interval '30 days'
    UNION ALL
    SELECT c.issue_id, c.created_at FROM comment c
    WHERE c.workspace_id = @ws AND c.author_type = 'member' AND c.author_id = @viewer
      AND c.deleted_at IS NULL AND c.source_task_id IS NULL AND c.via_plugin_id IS NULL
      AND c.actor_source IS NULL AND c.created_at >= now() - interval '30 days'
), actions AS (
    SELECT p.id AS pid, p.created_at AS acted FROM project p
    WHERE p.workspace_id = @ws AND p.creator_type = 'member' AND p.creator_id = @viewer
    UNION ALL
    SELECT i.project_id, a.acted FROM issue_actions a JOIN issue i ON i.id = a.issue_id
    WHERE i.workspace_id = @ws AND NOT EXISTS (
        SELECT 1 FROM activity_log l WHERE l.issue_id = i.id
          AND l.action = 'project_changed' AND l.created_at >= a.acted
    )
    UNION ALL
    SELECT s.project_id, m.created_at FROM chat_session s JOIN chat_message m ON m.chat_session_id = s.id
    LEFT JOIN agent_task_queue t ON t.id = m.task_id
    WHERE s.workspace_id = @ws AND s.creator_id = @viewer AND s.is_project_main AND NOT s.is_project_channel
      AND m.role = 'user' AND m.message_kind = 'message' AND NOT m.channel_ingested
      AND m.wakeup_id IS NULL AND t.autopilot_run_id IS NULL
      AND NOT COALESCE(t.context @> '{"project_checkin":true}'::jsonb, false)
      AND m.created_at >= now() - interval '30 days'
)
SELECT p.id FROM actions a JOIN project p ON p.id = a.pid
WHERE p.workspace_id = @ws AND p.archived_at IS NULL AND p.status NOT IN ('completed','cancelled')
  AND a.acted >= now() - interval '30 days'
  AND (p.visibility <> 'private' OR EXISTS (
      SELECT 1 FROM project_member pm WHERE pm.project_id = p.id AND pm.user_id = @viewer))
  AND (@pins_hidden::boolean OR NOT EXISTS (
      SELECT 1 FROM pinned_item pin WHERE pin.workspace_id = @ws AND pin.user_id = @viewer
        AND pin.item_type = 'project' AND pin.item_id = p.id))
GROUP BY p.id ORDER BY max(a.acted) DESC, p.id LIMIT 5;

-- name: ExistingSidebarProjects :many
-- Preserve prior automatic entries in the same order as the original sidebar.
SELECT p.id FROM project p
WHERE p.workspace_id = @ws AND p.archived_at IS NULL AND p.status NOT IN ('completed','cancelled')
  AND (p.visibility <> 'private' OR EXISTS (
      SELECT 1 FROM project_member pm WHERE pm.project_id = p.id AND pm.user_id = @viewer))
  AND (p.creator_id = @viewer OR (p.lead_type = 'member' AND p.lead_id = @viewer)
    OR EXISTS (SELECT 1 FROM chat_session s WHERE s.project_id = p.id AND s.creator_id = @viewer
        AND s.workspace_id = p.workspace_id AND s.is_project_main AND s.status = 'active'
        AND (s.id = p.chat_session_id OR EXISTS (
          SELECT 1 FROM project_member_chat mc WHERE mc.project_id = p.id AND mc.chat_session_id = s.id AND mc.user_id = @viewer))))
ORDER BY date_trunc('second', p.created_at), p.title, p.id;
