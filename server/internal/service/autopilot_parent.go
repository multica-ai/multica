package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/dispatch"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type AutopilotIssueTarget struct {
	ProjectID pgtype.UUID
	Leader    db.Agent
}

// LockAutopilotParent checks the same target on save and on dispatch. A child
// inherits its parent's current project unless the author chose another one.
// Keep both projects, the parent, and the grants we rely on stable until commit.
func LockAutopilotParent(ctx context.Context, q *db.Queries, ap db.Autopilot, human pgtype.UUID) (AutopilotIssueTarget, error) {
	if !human.Valid {
		return AutopilotIssueTarget{}, ErrProjectAccessDenied
	}
	parent, err := q.GetIssueInWorkspaceWithoutDescription(ctx, db.GetIssueInWorkspaceWithoutDescriptionParams{
		ID: ap.ParentIssueID, WorkspaceID: ap.WorkspaceID,
	})
	if err != nil {
		return AutopilotIssueTarget{}, err
	}
	projectID := ap.ProjectID
	if !projectID.Valid {
		projectID = parent.ProjectID
	}
	projects := []pgtype.UUID{parent.ProjectID}
	if projectID != parent.ProjectID {
		projects = append(projects, projectID)
	}
	// Project deletion detaches issues before deleting the project. Take
	// project locks first, then check for a concurrent move under the row lock.
	for _, id := range projects {
		if !id.Valid {
			continue
		}
		archived, err := q.LockAutopilotProject(ctx, db.LockAutopilotProjectParams{ID: id, WorkspaceID: ap.WorkspaceID})
		if err != nil {
			return AutopilotIssueTarget{}, err
		}
		if archived.Valid {
			return AutopilotIssueTarget{}, ErrProjectArchived
		}
	}
	lockedProject, err := q.LockAutopilotParent(ctx, db.LockAutopilotParentParams{
		ID: ap.ParentIssueID, WorkspaceID: ap.WorkspaceID,
	})
	if err != nil {
		return AutopilotIssueTarget{}, err
	}
	if lockedProject != parent.ProjectID {
		return AutopilotIssueTarget{}, ErrParentIssueNotFound
	}

	agentID := ap.AssigneeID
	if ap.AssigneeType == "squad" {
		squad, err := q.LockSquadForAutopilotAssignment(ctx, db.LockSquadForAutopilotAssignmentParams{ID: agentID, WorkspaceID: ap.WorkspaceID})
		if err != nil {
			return AutopilotIssueTarget{}, err
		}
		if squad.ArchivedAt.Valid {
			return AutopilotIssueTarget{}, ErrProjectAccessDenied
		}
		agentID = squad.LeaderID
	}
	agent, err := q.LockAgentForAutopilotAssignment(ctx, db.LockAgentForAutopilotAssignmentParams{ID: agentID, WorkspaceID: ap.WorkspaceID})
	if err != nil {
		return AutopilotIssueTarget{}, err
	}
	if agent.ArchivedAt.Valid {
		return AutopilotIssueTarget{}, ErrProjectAccessDenied
	}
	users := []pgtype.UUID{human}
	if agent.OwnerID.Valid && agent.OwnerID != human {
		users = append(users, agent.OwnerID)
	}
	for _, user := range users {
		if _, err := q.LockActiveMember(ctx, db.LockActiveMemberParams{WorkspaceID: ap.WorkspaceID, UserID: user}); err != nil {
			return AutopilotIssueTarget{}, err
		}
	}
	if err := q.LockAutopilotProjectMembers(ctx, db.LockAutopilotProjectMembersParams{
		WorkspaceID: ap.WorkspaceID, ProjectIds: projects, UserIds: users,
	}); err != nil {
		return AutopilotIssueTarget{}, err
	}
	if err := guardRunProjectsAccess(ctx, q, ap.WorkspaceID, agent, human, agent.OwnerID, projects...); err != nil {
		return AutopilotIssueTarget{}, err
	}
	def, _, err := issueworkflow.ForProject(ctx, q, ap.WorkspaceID, projectID)
	if !projectID.Valid {
		def, err = issueworkflow.OutsideProject(ctx, q, ap.WorkspaceID)
	}
	if err != nil {
		return AutopilotIssueTarget{}, err
	}
	return AutopilotIssueTarget{ProjectID: projectID, Leader: agent}, issueworkflow.CheckStatus(def, issueworkflow.StartStatus)
}

func lockParentForDispatch(ctx context.Context, q *db.Queries, ap db.Autopilot, run *db.AutopilotRun, actor pgtype.UUID, leader db.Agent) (pgtype.UUID, error) {
	if !actor.Valid {
		actor = ResolveAutopilotTriggerPrincipal(ctx, q, run.TriggerID, ap.ID, ap.WorkspaceID)
	}
	target, err := LockAutopilotParent(ctx, q, ap, actor)
	var workflowErr *issueworkflow.NotInWorkflowError
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrParentIssueNotFound) || errors.Is(err, ErrProjectArchived) || errors.Is(err, ErrProjectAccessDenied) || errors.As(err, &workflowErr) {
		return pgtype.UUID{}, &errDispatchSkipped{reason: "parent issue or destination project is unavailable", code: dispatch.ReasonTargetUnavailable}
	}
	if err != nil {
		return pgtype.UUID{}, err
	}

	// Follow the assignment -> autopilot lock order of UpdateAutopilot.
	// Never combine an admitted prompt/leader with a different destination.
	current, err := q.LockAutopilotForUpdate(ctx, db.LockAutopilotForUpdateParams{ID: ap.ID, WorkspaceID: ap.WorkspaceID})
	if err != nil {
		return pgtype.UUID{}, err
	}
	if target.Leader.ID != leader.ID || target.Leader.OwnerID != leader.OwnerID ||
		current.ParentIssueID != ap.ParentIssueID || current.ProjectID != ap.ProjectID ||
		current.ExecutionMode != ap.ExecutionMode || current.Status != ap.Status ||
		current.AssigneeID != ap.AssigneeID || current.AssigneeType != ap.AssigneeType {
		return pgtype.UUID{}, &errDispatchSkipped{reason: "autopilot changed before dispatch", code: dispatch.ReasonTargetUnavailable}
	}
	return target.ProjectID, nil
}
