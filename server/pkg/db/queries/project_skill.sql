-- name: AddProjectSkill :one
-- Serialize with the workspace, project and skill deletion sweeps. A
-- concurrent delete wins regardless of which operation took its lock first.
WITH eligible AS (
    SELECT 1
    WHERE EXISTS (SELECT 1 FROM workspace WHERE workspace.id = @workspace_id FOR KEY SHARE)
      AND EXISTS (SELECT 1 FROM project WHERE project.id = @project_id
                  AND project.workspace_id = @workspace_id AND project.archived_at IS NULL FOR SHARE)
      AND EXISTS (SELECT 1 FROM skill WHERE skill.id = @skill_id
                  AND skill.workspace_id = @workspace_id AND skill.revision = @revision
                  AND skill.visibility = @visibility AND skill.visible_to = @visible_to::uuid[] FOR SHARE)
), added AS (
    INSERT INTO project_skill (workspace_id, project_id, skill_id)
    SELECT @workspace_id, @project_id, @skill_id FROM eligible
    ON CONFLICT DO NOTHING
    RETURNING 1
)
SELECT EXISTS(SELECT 1 FROM added) AS inserted FROM eligible;

-- name: RemoveProjectSkill :execrows
DELETE FROM project_skill
WHERE workspace_id = @workspace_id AND project_id = @project_id AND skill_id = @skill_id;

-- name: ListProjectSkillSummaries :many
SELECT s.id, s.name, s.description, s.created_by, s.visibility, s.visible_to
FROM project_skill ps
JOIN skill s ON s.id = ps.skill_id AND s.workspace_id = ps.workspace_id
WHERE ps.workspace_id = @workspace_id AND ps.project_id = @project_id
ORDER BY s.name, s.id;

-- name: ListIssueProjectSkills :many
-- Only unbound skills are candidates. An enabled agent binding already
-- supplied the skill, and a disabled binding vetoes automatic mounting.
-- Resolve passes the requested subset of the dispatch receipt.
SELECT ps.binding_id, sqlc.embed(s)
FROM project_skill ps
JOIN issue i ON i.project_id = ps.project_id AND i.workspace_id = ps.workspace_id
JOIN project p ON p.id = ps.project_id AND p.workspace_id = ps.workspace_id
JOIN skill s ON s.id = ps.skill_id AND s.workspace_id = ps.workspace_id
WHERE ps.workspace_id = @workspace_id AND ps.project_id = @project_id
  AND i.id = @issue_id
  AND NOT EXISTS (SELECT 1 FROM agent_skill a WHERE a.agent_id = @agent_id AND a.skill_id = ps.skill_id)
  AND (@all_skills::boolean OR ps.skill_id = ANY(@skill_ids::uuid[]))
ORDER BY s.name, s.id;
