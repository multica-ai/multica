package handler

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/qoderruntime"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The issue snapshot is written atomically with delivery. These are only
// the additional skills delivered via the project, never an authority to
// fetch another skill added between claim and download.
type projectSkillGrant struct {
	ProjectID string `json:"project_id"`
	SkillID   string `json:"skill_id"`
	BindingID string `json:"binding_id"`
	Revision  int64  `json:"revision"`
}

// A nil filter is the initial claim. Delivery and download re-read only
// grants already selected, including the issue's current project and the
// agent's current overrides. No project skill counts as an agent binding
// for visibility purposes.
func issueProjectSkills(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, agent db.Agent, projectID pgtype.UUID, filter []projectSkillGrant) ([]db.Skill, []projectSkillGrant, error) {
	if !agent.OwnerID.Valid {
		return nil, nil, nil
	}
	params := db.ListIssueProjectSkillsParams{WorkspaceID: agent.WorkspaceID, ProjectID: projectID, IssueID: task.IssueID, AgentID: agent.ID, AllSkills: filter == nil}
	for _, grant := range filter {
		id, err := util.ParseUUID(grant.SkillID)
		if err != nil {
			return nil, nil, err
		}
		params.SkillIds = append(params.SkillIds, id)
	}
	rows, err := q.ListIssueProjectSkills(ctx, params)
	if err != nil || len(rows) == 0 {
		return nil, nil, err
	}
	viewer, err := taskRunSkillViewer(ctx, q, agent.WorkspaceID, task, agent.OwnerID)
	if err != nil || len(viewer.principals) == 0 {
		return nil, nil, err
	}
	var skills []db.Skill
	var grants []projectSkillGrant
	for _, row := range rows {
		s := row.Skill
		if !viewer.canViewSkill(skillAccessOf(s)) {
			continue
		}
		skills = append(skills, s)
		grants = append(grants, projectSkillGrant{ProjectID: uuidToString(projectID), SkillID: uuidToString(s.ID), BindingID: uuidToString(row.BindingID), Revision: s.Revision})
	}
	return skills, grants, nil
}

func (h *Handler) attachProjectSkills(ctx context.Context, task db.AgentTaskQueue, agent db.Agent, runtime db.AgentRuntime, issue db.Issue, target *TaskAgentData, refs bool) ([]projectSkillGrant, error) {
	if !issue.ProjectID.Valid || runtime.Provider == qoderruntime.Provider || task.ChatSessionID.Valid || isQuickCreateTask(&task) {
		return nil, nil
	}
	skills, grants, err := issueProjectSkills(ctx, h.Queries, task, agent, issue.ProjectID, nil)
	if err != nil || len(skills) == 0 {
		return nil, err
	}
	// An agent binding could have been removed since the resident list
	// was read. Only keep contributions absent from the actual payload.
	existing := claimedWorkspaceSkills(target, refs)
	n := 0
	for i, g := range grants {
		if !existing[g.SkillID] {
			skills[n], grants[n] = skills[i], g
			n++
		}
	}
	if n == 0 {
		return nil, nil
	}
	skills, grants = skills[:n], grants[:n]
	bundles, references, err := h.TaskService.BuildWorkspaceSkillBundles(ctx, skills)
	if err != nil {
		return nil, err
	}
	// Preserve the existing resident and built-in order. The daemon allocates
	// collision-free invocation names across this entire list. Explicit mounts
	// are added last and already deduplicate by workspace skill ID.
	if refs {
		target.SkillRefs = append(target.SkillRefs, references...)
	} else {
		target.Skills = append(target.Skills, bundles...)
	}
	return grants, nil
}

func checkProjectSkillGrants(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, agent db.Agent, grants []projectSkillGrant) ([]db.Skill, error) {
	projectID, err := util.ParseUUID(grants[0].ProjectID)
	if err != nil {
		return nil, err
	}
	skills, current, err := issueProjectSkills(ctx, q, task, agent, projectID, grants)
	if err != nil || !slices.Equal(grants, current) {
		return nil, err
	}
	return skills, nil
}

func (h *Handler) resolveProjectSkillBundles(ctx context.Context, task db.AgentTaskQueue, workspaceID pgtype.UUID, missing map[string]bool) ([]service.AgentSkillData, error) {
	if !task.IssueID.Valid || len(missing) == 0 {
		return nil, nil
	}
	snapshot, ok := decodeIssueStateSnapshot(task.IssueSnapshot)
	if !ok {
		return nil, nil
	}
	var wanted []projectSkillGrant
	for _, grant := range snapshot.ProjectSkills {
		if missing[grant.SkillID] {
			wanted = append(wanted, grant)
		}
	}
	if len(wanted) == 0 {
		return nil, nil
	}
	agent, err := h.Queries.GetAgent(ctx, task.AgentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil || agent.WorkspaceID != workspaceID || agent.RuntimeID != task.RuntimeID {
		return nil, err
	}
	projectID, err := util.ParseUUID(wanted[0].ProjectID)
	if err != nil {
		return nil, err
	}
	allowed, err := projectaccess.TaskMayBeDelivered(ctx, h.Queries, task, agent, projectID)
	if err != nil || !allowed {
		return nil, err
	}
	skills, err := checkProjectSkillGrants(ctx, h.Queries, task, agent, wanted)
	if err != nil || len(skills) == 0 {
		return nil, err
	}
	bundles, _, err := h.TaskService.BuildWorkspaceSkillBundles(ctx, skills)
	return bundles, err
}
